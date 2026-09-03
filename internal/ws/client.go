package ws

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"go-im-demo/internal/grpc"
	"go-im-demo/internal/logger"
	"go-im-demo/internal/model"
	"go-im-demo/internal/service"
	pb "go-im-demo/proto/chat"

	"github.com/gorilla/websocket"
)

// 连接治理参数：
//   - pingPeriod：服务端主动下发 Ping 的周期（必须小于 pongWait，留余量防误杀）
//   - pongWait：读超时；超时未收到任何数据/Pong 即判定连接死亡并回收
//   - writeWait：单次写超时，写不出去即断开，避免写端无限阻塞
//   - maxMsgSize：单条消息读取上限，防止超大消息占用内存
const (
	pingPeriod = 54 * time.Second
	pongWait   = 60 * time.Second
	writeWait  = 10 * time.Second
	maxMsgSize = 4096
)

// Client 代表一个 WebSocket 连接
type Client struct {
	UserID      uint
	UserName    string
	Conn        *websocket.Conn
	Send        chan []byte
	MsgService  *service.MessageService
	UserService *service.UserService
	RoomService *service.RoomService

	mu     sync.Mutex // 保护 Send channel 的发送与关闭互斥
	closed bool       // Send 是否已关闭
}

type Message struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Content string `json:"content"`
	Time    int64  `json:"time"`
}

func NewClient(userID uint, userName string, conn *websocket.Conn,
	msgService *service.MessageService,
	userService *service.UserService,
	roomService *service.RoomService,
) *Client {
	return &Client{
		UserID:      userID,
		UserName:    userName,
		Conn:        conn,
		Send:        make(chan []byte, 256),
		MsgService:  msgService,
		UserService: userService,
		RoomService: roomService,
	}
}

func (c *Client) ReadPump(hub *Hub) {
	defer func() {
		hub.Unregister(c.UserName)
		c.shutdownSend()
		c.Conn.Close()
		logger.L.Infow("用户断开连接", "user", c.UserName)
	}()

	// 读侧保护：限制单条消息大小；收到协议层 Pong 即续期读超时并刷新 Redis 在线状态
	c.Conn.SetReadLimit(maxMsgSize)
	c.Conn.SetReadDeadline(time.Now().Add(pongWait))
	c.Conn.SetPongHandler(func(string) error {
		c.Conn.SetReadDeadline(time.Now().Add(pongWait))
		_ = service.RefreshUserOnline(c.UserName)
		return nil
	})

	for {
		_, rawMsg, err := c.Conn.ReadMessage()
		if err != nil {
			break
		}
		// 任何一条数据都说明客户端存活，续期读超时
		c.Conn.SetReadDeadline(time.Now().Add(pongWait))

		var typeMsg struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(rawMsg, &typeMsg); err == nil && typeMsg.Type == "ping" {
			// 兼容旧的客户端应用层 JSON 心跳
			c.safeSend([]byte(`{"type":"pong"}`))
			_ = service.RefreshUserOnline(c.UserName)
			continue
		}

		var msg Message
		if err := json.Unmarshal(rawMsg, &msg); err != nil {
			logger.L.Warnw("JSON解析失败", "error", err)
			continue
		}
		msg.From = c.UserName
		msg.Time = time.Now().Unix()

		// 特殊命令处理
		if strings.HasPrefix(msg.Content, "/") {
			if msg.Content == "/online" {
				onlineUsers := hub.OnlineUsers()
				jsonUsers, _ := json.Marshal(onlineUsers)
				hub.SendToUser(c.UserName, jsonUsers)
				continue
			}
			// 群聊命令
			if result := hub.HandleRoomCommand(msg.Content, c.UserName, c.RoomService, c.UserID); result != nil {
				c.safeSend(result)
				continue
			}
		}

		// 消息校验
		if msg.To == "" {
			c.safeSend([]byte("消息缺少接收人"))
			continue
		}
		if msg.To == c.UserName {
			c.safeSend([]byte("不能给自己发消息"))
			continue
		}

		// 群聊消息：to 以 # 开头
		if strings.HasPrefix(msg.To, "#") {
			roomName := msg.To[1:]
			room, err := c.RoomService.GetRoomByName(roomName)
			if err != nil {
				c.safeSend([]byte("房间不存在: " + roomName))
				continue
			}
			jsonData, _ := json.Marshal(msg)
			hub.BroadcastToRoom(roomName, c.UserName, jsonData)
			// 异步落库
			go func() {
				c.RoomService.SaveRoomMessage(&model.RoomMessage{
					RoomID:  room.ID,
					FromID:  c.UserID,
					Content: msg.Content,
				})
			}()
			continue
		}

		// 单聊消息处理
		jsonData, err := json.Marshal(msg)
		if err != nil {
			c.safeSend([]byte("系统错误：消息发送失败"))
			continue
		}

		if success := hub.SendToUser(msg.To, jsonData); success {
			if targetClient, ok := hub.GetClient(msg.To); ok {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					_, err := grpc.ChatClient.SendMessage(ctx, &pb.SendMessageReq{
						FromId:  uint64(c.UserID),
						ToId:    uint64(targetClient.UserID),
						Content: msg.Content,
						IsRead:  true,
					})
					if err != nil {
						logger.L.Errorw("gRPC落库失败(在线)", "error", err)
					}
				}()
			}
		} else {
			targetUser, err := c.UserService.GetUserByUsername(msg.To)
			if err != nil {
				c.safeSend([]byte("系统错误：目标用户不存在"))
				continue
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, err := grpc.ChatClient.SendMessage(ctx, &pb.SendMessageReq{
					FromId:  uint64(c.UserID),
					ToId:    uint64(targetUser.ID),
					Content: msg.Content,
					IsRead:  false,
				})
				if err != nil {
					logger.L.Errorw("gRPC落库失败(离线)", "error", err)
				}
			}()
			c.safeSend([]byte("系统提示：对方不在线，消息已离线保存"))
		}
	}
}

func (c *Client) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.Conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.Send:
			if !ok {
				return
			}
			c.Conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.Conn.WriteMessage(websocket.TextMessage, message); err != nil {
				logger.L.Errorw("发送消息失败", "user", c.UserName, "error", err)
				return
			}
		case <-ticker.C:
			// 周期主动下发协议层 Ping，客户端（浏览器/gorilla）自动回 Pong
			c.Conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// safeSend 向自己的发送队列投递消息（非阻塞），队列满/已关闭时丢弃并告警。
// 用于 ReadPump 内部回包，避免慢客户端把读循环自身堵死。
func (c *Client) safeSend(message []byte) {
	if !c.trySend(message) {
		logger.L.Warnw("发送队列已满，丢弃消息", "user", c.UserName)
	}
}

// trySend 带锁的非阻塞投递：队列满返回 false；Send 已关闭时安全返回 false（不会 panic）。
func (c *Client) trySend(message []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	select {
	case c.Send <- message:
		return true
	default:
		return false
	}
}

// shutdownSend 幂等关闭 Send channel，与 trySend 互斥，避免 close 与发送的竞态。
func (c *Client) shutdownSend() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		close(c.Send)
		c.closed = true
	}
}

// Kick 强制下线慢客户端：关闭底层连接，触发 ReadPump 读错误退出 → Unregister 清理。
func (c *Client) Kick() {
	c.Conn.Close()
}
