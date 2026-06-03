package ws

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"go-im-demo/internal/filter"
	"go-im-demo/internal/grpc"
	"go-im-demo/internal/logger"
	"go-im-demo/internal/model"
	"go-im-demo/internal/service"
	pb "go-im-demo/proto/chat"

	"github.com/gorilla/websocket"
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
		close(c.Send)
		c.Conn.Close()
		logger.L.Infow("用户断开连接", "user", c.UserName)
	}()

	for {
		_, rawMsg, err := c.Conn.ReadMessage()
		if err != nil {
			break
		}

		var typeMsg struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(rawMsg, &typeMsg); err == nil && typeMsg.Type == "ping" {
			c.Send <- []byte(`{"type":"pong"}`)
			service.RefreshUserOnline(c.UserName)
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
				c.Send <- result
				continue
			}
		}

		// 消息校验
		if msg.To == "" {
			c.Send <- []byte("消息缺少接收人")
			continue
		}
		if msg.To == c.UserName {
			c.Send <- []byte("不能给自己发消息")
			continue
		}

		// 敏感词过滤
		if word := filter.DefaultFilter.FindOne(msg.Content); word != "" {
			c.Send <- []byte("消息包含敏感词，发送失败")
			logger.L.Warnw("敏感词拦截", "user", c.UserName, "word", word)
			continue
		}

		// 群聊消息：to 以 # 开头
		if strings.HasPrefix(msg.To, "#") {
			roomName := msg.To[1:]
			room, err := c.RoomService.GetRoomByName(roomName)
			if err != nil {
				c.Send <- []byte("房间不存在: " + roomName)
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
			c.Send <- []byte("系统错误：消息发送失败")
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
				c.Send <- []byte("系统错误：目标用户不存在")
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
			c.Send <- []byte("系统提示：对方不在线，消息已离线保存")
		}
	}
}

func (c *Client) WritePump() {
	defer func() {
		c.Conn.Close()
	}()

	for message := range c.Send {
		err := c.Conn.WriteMessage(websocket.TextMessage, message)
		if err != nil {
			logger.L.Errorw("发送消息失败", "user", c.UserName, "error", err)
			break
		}
	}
}
