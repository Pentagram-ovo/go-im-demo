package router

import (
	"encoding/json"
	"net/http"

	"go-im-demo/config"
	"go-im-demo/internal/api"
	"go-im-demo/internal/logger"
	"go-im-demo/internal/middleware"
	"go-im-demo/internal/service"
	"go-im-demo/internal/ws"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

var (
	hub      = ws.NewHub()
	upgrader = websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
)

func GetHub() *ws.Hub {
	return hub
}

func SetupRouter(
	userHandler *api.UserHandler,
	messageHandler *api.MessageHandler,
	messageService *service.MessageService,
	userService *service.UserService,
	roomService *service.RoomService,
	rlCfg config.RateLimitConfig,
) *gin.Engine {
	r := gin.Default()
	r.Use(middleware.Cors())

	// 限流中间件
	if rlCfg.Enabled {
		r.Use(middleware.GlobalRateLimit(int(rlCfg.GlobalRPS), int(rlCfg.GlobalRPS)))
		r.Use(middleware.PerIPRateLimit(int(rlCfg.PerIPRPS), int(rlCfg.PerIPRPS)*2))
	}

	// 静态文件
	r.StaticFile("/", "./public/index.html")
	r.StaticFile("/login.html", "./public/login.html")
	r.Static("/static", "./public/static")

	// REST 接口（注册/登录有独立限流）
	registerGroup := r.Group("/register")
	if rlCfg.Enabled {
		registerGroup.Use(middleware.RegisterRateLimit(int(rlCfg.RegisterRPS)))
	}
	registerGroup.POST("", userHandler.Register)

	loginGroup := r.Group("/login")
	if rlCfg.Enabled {
		loginGroup.Use(middleware.LoginRateLimit(int(rlCfg.LoginRPS)))
	}
	loginGroup.POST("", userHandler.Login)

	r.GET("/messages", messageHandler.GetHistory)

	// WebSocket
	r.GET("/ws", func(c *gin.Context) {
		handleWebSocket(c, messageService, userService, roomService)
	})

	return r
}

func handleWebSocket(c *gin.Context, msgService *service.MessageService, userService *service.UserService, roomService *service.RoomService) {
	token := c.Query("token")
	if token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "缺少token"})
		return
	}
	claims, err := middleware.ParseToken(token)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "无效token"})
		return
	}
	if claims.UserName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效用户信息"})
		return
	}

	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		logger.L.Errorw("WebSocket升级失败", "error", err)
		return
	}

	client := ws.NewClient(claims.UserID, claims.UserName, conn, msgService, userService, roomService)
	hub.Register(claims.UserName, client)

	// 拉取离线消息
	unreadMsgs, err := msgService.GetUnreadMessages(claims.UserID)
	if err != nil {
		logger.L.Errorw("拉取离线消息失败", "userID", claims.UserID, "error", err)
	} else {
		for _, msg := range unreadMsgs {
			fromUser, err := userService.GetUserById(msg.FromID)
			if err != nil {
				logger.L.Errorw("获取发送者信息失败", "error", err)
				continue
			}
			pushMsg := map[string]interface{}{
				"from":    fromUser.Username,
				"to":      claims.UserName,
				"content": msg.Content,
				"time":    msg.CreatedAt.Unix(),
			}
			data, _ := json.Marshal(pushMsg)
			client.Send <- data

			if err := msgService.MarkAsRead(msg.ID); err != nil {
				logger.L.Errorw("标记已读失败", "msgID", msg.ID, "error", err)
			}
		}
	}

	client.Send <- []byte("欢迎 " + claims.UserName + " 加入聊天室！")

	go client.WritePump()
	go client.ReadPump(hub)

	logger.L.Infow("用户上线", "user", claims.UserName)
}
