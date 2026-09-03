package ws

import (
	"encoding/json"
	"go-im-demo/internal/logger"
	"go-im-demo/internal/middleware"
	"go-im-demo/internal/service"
	"strings"
	"sync"
)

// Hub 管理所有在线连接和房间
type Hub struct {
	clients sync.Map // key: username(string), value: *Client
	rooms   sync.Map // key: roomName(string), value: *sync.Map[username]struct{}
}

// NewHub 创建一个新的 Hub
func NewHub() *Hub {
	return &Hub{}
}

// Register 将用户连接注册到 Hub
func (h *Hub) Register(username string, client *Client) {
	h.clients.Store(username, client)
	err := service.AddUserOnline(username)
	if err != nil {
		logger.L.Errorw("添加在线用户失败", "user", username, "error", err)
	}
}

// Unregister 从 Hub 中移除用户连接，同时从所有房间移除
func (h *Hub) Unregister(username string) {
	h.clients.Delete(username)
	h.rooms.Range(func(key, value interface{}) bool {
		roomUsers := value.(*sync.Map)
		roomUsers.Delete(username)
		return true
	})
	err := service.RemoveUserOnline(username)
	if err != nil {
		logger.L.Errorw("移除在线用户失败", "user", username, "error", err)
	}
}

// GetClient 获取指定用户的连接
func (h *Hub) GetClient(username string) (*Client, bool) {
	value, ok := h.clients.Load(username)
	if !ok {
		return nil, false
	}
	return value.(*Client), true
}

// SendToUser 向指定用户发送消息
func (h *Hub) SendToUser(username string, message []byte) bool {
	client, ok := h.GetClient(username)
	if !ok {
		return false
	}
	if client.trySend(message) {
		return true
	}
	// 发送队列已满 = 慢客户端（消费不动），踢掉而不是阻塞发送方/广播者，
	// 避免单个慢用户拖垮整个群聊广播。ReadPump 读到连接关闭后自行完成清理。
	h.clients.Delete(username)
	client.Kick()
	logger.L.Warnw("慢客户端已被下线", "user", username)
	return false
}

// OnlineUsers 返回当前在线用户名列表
func (h *Hub) OnlineUsers() []string {
	users, err := service.GetOnlineUsers()
	if err != nil {
		logger.L.Errorw("获取在线用户失败", "error", err)
		return nil
	}
	return users
}

// JoinRoom 将用户加入房间
func (h *Hub) JoinRoom(roomName, username string) {
	roomVal, _ := h.rooms.LoadOrStore(roomName, &sync.Map{})
	roomUsers := roomVal.(*sync.Map)
	roomUsers.Store(username, struct{}{})
	logger.L.Infow("用户加入房间", "user", username, "room", roomName)
}

// LeaveRoom 用户离开房间
func (h *Hub) LeaveRoom(roomName, username string) {
	if roomVal, ok := h.rooms.Load(roomName); ok {
		roomUsers := roomVal.(*sync.Map)
		roomUsers.Delete(username)
	}
}

// BroadcastToRoom 向房间内所有用户广播消息（排除发送者）
func (h *Hub) BroadcastToRoom(roomName, senderName string, message []byte) {
	if roomVal, ok := h.rooms.Load(roomName); ok {
		roomUsers := roomVal.(*sync.Map)
		roomUsers.Range(func(key, value interface{}) bool {
			username := key.(string)
			if username != senderName {
				h.SendToUser(username, message)
			}
			return true
		})
	}
}

// GetRoomMembers 获取房间内在线成员
func (h *Hub) GetRoomMembers(roomName string) []string {
	var members []string
	if roomVal, ok := h.rooms.Load(roomName); ok {
		roomUsers := roomVal.(*sync.Map)
		roomUsers.Range(func(key, value interface{}) bool {
			members = append(members, key.(string))
			return true
		})
	}
	return members
}

// Shutdown 关闭所有WebSocket连接
func (h *Hub) Shutdown() {
	h.clients.Range(func(key, value interface{}) bool {
		if client, ok := value.(*Client); ok {
			client.Conn.Close()
		}
		return true
	})
	logger.L.Info("所有WebSocket连接已关闭")
}

// HandleRoomCommand 处理群聊相关命令，返回是否已处理
func (h *Hub) HandleRoomCommand(cmd string, username string, roomSvc *service.RoomService, userID uint) []byte {
	switch {
	case cmd == "/roomsall":
		rooms, err := roomSvc.GetAllRooms()
		if err != nil {
			return []byte("获取房间列表失败")
		}
		infos := make([]map[string]interface{}, 0, len(rooms))
		for _, r := range rooms {
			infos = append(infos, map[string]interface{}{
				"name":       r.Name,
				"is_private": r.Password != "",
				"joined":     roomSvc.IsMember(r.ID, userID),
			})
		}
		data, _ := json.Marshal(map[string]interface{}{"type": "rooms_all", "rooms": infos})
		return data

	case cmd == "/rooms":
		rooms, err := roomSvc.GetUserRooms(userID)
		if err != nil {
			return []byte("获取房间列表失败")
		}
		infos := make([]map[string]interface{}, 0, len(rooms))
		for _, r := range rooms {
			infos = append(infos, map[string]interface{}{
				"name":       r.Name,
				"is_private": r.Password != "",
			})
		}
		data, _ := json.Marshal(map[string]interface{}{"type": "rooms", "rooms": infos})
		return data

	case len(cmd) > 8 && cmd[:8] == "/create ":
		roomName, password := splitRoomCmd(cmd[8:])
		room, err := roomSvc.CreateRoom(roomName, userID, password)
		if err != nil {
			return []byte("创建失败: " + err.Error())
		}
		h.JoinRoom(room.Name, username)
		return []byte("房间 " + roomName + " 创建成功，已自动加入")

	case len(cmd) > 6 && cmd[:6] == "/join ":
		roomName, password := splitRoomCmd(cmd[6:])
		room, err := roomSvc.GetRoomByName(roomName)
		if err != nil {
			return []byte("房间不存在: " + roomName)
		}
		if room.Password != "" && password == "" {
			return []byte("该房间需要密码，请先输入密码")
		}
		if room.Password != "" && !middleware.CheckPassword(password, room.Password) {
			return []byte("加入失败: 房间密码错误")
		}
		if err := roomSvc.JoinRoom(room.ID, userID); err != nil {
			return []byte("加入房间失败")
		}
		h.JoinRoom(roomName, username)
		h.BroadcastToRoom(roomName, username, []byte("系统: "+username+" 加入了房间"))
		return []byte("已加入房间: " + roomName)

	case len(cmd) > 7 && cmd[:7] == "/leave ":
		roomName := cmd[7:]
		room, err := roomSvc.GetRoomByName(roomName)
		if err != nil {
			return []byte("房间不存在")
		}
		roomSvc.LeaveRoom(room.ID, userID)
		h.LeaveRoom(roomName, username)
		h.BroadcastToRoom(roomName, username, []byte("系统: "+username+" 离开了房间"))
		return []byte("已离开房间: " + roomName)
	}
	return nil
}

// splitRoomCmd 解析 "房间名|密码"，公开房间不带密码
func splitRoomCmd(raw string) (name, password string) {
	if idx := strings.Index(raw, "|"); idx >= 0 {
		return raw[:idx], raw[idx+1:]
	}
	return raw, ""
}
