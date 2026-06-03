package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go-im-demo/config"
	"go-im-demo/internal/api"
	"go-im-demo/internal/filter"
	"go-im-demo/internal/grpc"
	"go-im-demo/internal/logger"
	"go-im-demo/internal/middleware"
	"go-im-demo/internal/model"
	"go-im-demo/internal/router"
	"go-im-demo/internal/service"
	pb "go-im-demo/proto/chat"

	grpclib "google.golang.org/grpc"
)

func main() {
	cfg, err := config.LoadConfig("config/config.yaml")
	if err != nil {
		panic("加载配置失败: " + err.Error())
	}

	middleware.InitJWT(cfg.JWT.Secret)
	logger.Init(cfg.Log.Level, cfg.Log.Format)
	defer logger.Sync()

	// 初始化敏感词过滤器
	if err := filter.DefaultFilter.LoadFromFile(cfg.SensitiveWordsFile); err != nil {
		logger.L.Warnw("加载敏感词库失败", "error", err)
	} else {
		logger.L.Info("敏感词过滤器初始化完成")
	}

	// 1. 初始化数据库和 Redis
	config.WaitForMySQL(cfg.MySQL)
	config.InitMysql(cfg.MySQL)
	config.InitRedis(cfg.Redis)
	model.InitMessageTable()
	model.InitUserTable()
	model.InitRoomTables()

	// 2. 初始化服务
	userService := service.NewUserService()
	messageService := service.NewMessageService(config.DB)
	roomService := service.NewRoomService(config.DB)

	// 3. 初始化 handler
	userHandler := api.NewUserHandler(userService)
	messageHandler := api.NewMessageHandler(messageService, userService)
	if err := grpc.InitChatClient("localhost:" + cfg.Server.GRPCPort); err != nil {
		logger.L.Fatalw("gRPC客户端连接失败", "error", err)
	}

	// gRPC 服务
	lis, err := net.Listen("tcp", ":"+cfg.Server.GRPCPort)
	if err != nil {
		logger.L.Fatalw("gRPC端口监听失败", "error", err)
	}
	gRPCServer := grpclib.NewServer()
	pb.RegisterChatServiceServer(gRPCServer, grpc.NewChatServer(userService, messageService))
	go func() {
		logger.L.Infow("gRPC服务启动", "port", cfg.Server.GRPCPort)
		if err := gRPCServer.Serve(lis); err != nil {
			logger.L.Fatalw("gRPC服务异常退出", "error", err)
		}
	}()

	// 4. HTTP 服务
	r := router.SetupRouter(userHandler, messageHandler, messageService, userService, roomService, cfg.RateLimit)
	srv := &http.Server{
		Addr:         ":" + cfg.Server.Port,
		Handler:      r,
		ReadTimeout:  cfg.Server.ReadTimeout,
		WriteTimeout: cfg.Server.WriteTimeout,
	}

	go func() {
		logger.L.Infow("HTTP服务启动", "port", cfg.Server.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.L.Fatalw("HTTP服务启动失败", "error", err)
		}
	}()

	// 5. 等待信号，优雅关闭
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.L.Info("收到关闭信号，开始优雅关闭...")

	shutdownTimeout := cfg.Server.ShutdownTimeout
	if shutdownTimeout == 0 {
		shutdownTimeout = 30 * time.Second
	}

	// 先关闭 HTTP
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.L.Errorw("HTTP服务关闭失败", "error", err)
	}
	logger.L.Info("HTTP服务已关闭")

	// 关闭 WebSocket 连接
	router.GetHub().Shutdown()

	// 关闭 gRPC
	gRPCServer.GracefulStop()
	logger.L.Info("gRPC服务已关闭")

	// 关闭数据库连接
	config.CloseDB()
	config.CloseRedis()

	logger.L.Info("服务已安全退出")
}
