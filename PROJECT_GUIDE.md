# go-im-demo 项目深度解析

> 从零到一理解这个即时通讯系统：它做什么、怎么实现、如何架构。

---

## 目录

1. [项目概述](#1-项目概述)
2. [启动流程：main.go 做了什么](#2-启动流程maingo-做了什么)
3. [分层架构总览](#3-分层架构总览)
4. [模块一：用户系统](#4-模块一用户系统)
5. [模块二：单聊消息](#5-模块二单聊消息)
6. [模块三：群聊房间](#6-模块三群聊房间)
7. [模块四：在线状态管理](#7-模块四在线状态管理)
8. [模块五：gRPC 内部通信](#8-模块五grpc-内部通信)
9. [模块六：配置管理](#9-模块六配置管理)
10. [模块七：结构化日志](#10-模块七结构化日志)
11. [模块八：优雅关闭](#11-模块八优雅关闭)
12. [前端架构](#12-前端架构)
13. [数据库表设计](#13-数据库表设计)
14. [Docker 部署](#14-docker-部署)
15. [压测工具](#15-压测工具)
16. [完整数据流 Walkthrough](#16-完整数据流-walkthrough)

---

## 1. 项目概述

**go-im-demo** 是一个基于 Go 语言的实时即时通讯（IM）系统，支持：

- **用户认证**：注册 / 登录，JWT 鉴权，bcrypt 密码加密
- **单聊**：WebSocket 实时消息，在线直推 + 离线暂存 + 上线自动推送
- **群聊**：创建/加入/离开房间，房间内消息广播，消息持久化
- **在线状态**：Redis 管理在线用户，心跳保活（60s TTL）
- **历史消息**：分页查询双向聊天记录
- **容器化**：Docker + Docker Compose 一键部署

**核心数据流**：浏览器 ↔ WebSocket ↔ Hub（连接中心）↔ gRPC（落库）↔ MySQL

---

## 2. 启动流程：main.go 做了什么

`main.go` 是整个系统的入口和编排器，按顺序执行 5 个阶段：

### 阶段一：加载配置
```go
cfg, err := config.LoadConfig("config/config.yaml")
```
读取 `config.yaml`，用 Viper 解析为 `Config` 结构体，并支持环境变量覆盖。

### 阶段二：初始化基础设施
```go
middleware.InitJWT(cfg.JWT.Secret)        // JWT 密钥
logger.Init(cfg.Log.Level, cfg.Log.Format) // Zap 日志
config.WaitForMySQL(cfg.MySQL)             // 等待 MySQL 就绪（最多 30 次重试）
config.InitMysql(cfg.MySQL)               // MySQL 连接池
config.InitRedis(cfg.Redis)               // Redis 连接
model.InitMessageTable()                  // AutoMigrate 建表
model.InitUserTable()
model.InitRoomTables()
```

### 阶段三：创建服务层
```go
userService    := service.NewUserService()
messageService := service.NewMessageService(config.DB)
roomService    := service.NewRoomService(config.DB)
```
`messageService` 创建时内部启动了一个后台 goroutine（`saveWorker`）专门异步写库。

### 阶段四：启动 gRPC + HTTP
```go
// gRPC 服务在 goroutine 中启动，端口 50051
grpc.InitChatClient("localhost:50051")    // 自己连自己的 gRPC（同进程内）

// HTTP 服务在 goroutine 中启动，端口 8080
srv := &http.Server{Addr: ":8080", Handler: r}
go srv.ListenAndServe()
```

### 阶段五：等待退出信号，优雅关闭
```go
signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
<-quit  // 阻塞直到收到信号

srv.Shutdown(ctx)         // 1. 停止接收 HTTP 请求
router.GetHub().Shutdown() // 2. 关闭所有 WebSocket 连接
gRPCServer.GracefulStop() // 3. 等待 gRPC inflight 完成
config.CloseDB()          // 4. 释放 MySQL 连接池
config.CloseRedis()       // 5. 释放 Redis 连接
```

---

## 3. 分层架构总览

```
┌─────────────────────────────────────────────────┐
│                   public/                         │
│  index.html  login.html  static/app.js           │  ← 前端（浏览器）
└────────────────────┬────────────────────────────┘
                     │ HTTP / WebSocket
┌────────────────────▼────────────────────────────┐
│              internal/router/                     │
│  SetupRouter():                                  │  ← 路由层
│    POST /register  → userHandler.Register        │
│    POST /login     → userHandler.Login           │
│    GET  /messages  → messageHandler.GetHistory   │
│    GET  /ws        → handleWebSocket (升级+连接)  │
└────┬───────────────────────────────┬────────────┘
     │                               │
┌────▼──────┐                  ┌─────▼─────────────┐
│ api/      │                  │      ws/           │
│ Handler   │                  │  Hub (连接管理器)    │  ← 核心层
│ (REST)    │                  │  Client (读写协程)  │
└────┬──────┘                  └─────┬─────────────┘
     │                               │
┌────▼───────────────────────────────▼────────────┐
│               internal/service/                  │
│  UserService  MessageService  RoomService        │  ← 业务逻辑层
│  online_service.go (Redis 在线状态)              │
└────┬────────────────────────────┬──────────────┘
     │                            │
┌────▼──────┐              ┌──────▼──────┐
│  MySQL    │              │   Redis     │         ← 数据层
│ (GORM)    │              │ (go-redis)  │
└───────────┘              └─────────────┘
```

**跨层横切**：
- `internal/middleware/` — JWT 认证、CORS、bcrypt 加密
- `internal/logger/` — Zap 结构化日志
- `internal/grpc/` — gRPC Server + Client（消息落库专用通道）
- `config/` — Viper 配置管理

---

## 4. 模块一：用户系统

### 涉及文件
`internal/model/user.go` `internal/service/user_service.go` `internal/api/user_handler.go` `internal/middleware/jwt.go` `internal/middleware/bcrypt.go`

### 4.1 数据模型

```go
// internal/model/user.go
type User struct {
    ID        uint      `gorm:"primaryKey"`
    Username  string    `gorm:"uniqueIndex;size:64;not null" json:"username"`
    Password  string    `gorm:"size:255;not null" json:"-"`   // json:"-" 防止泄露
    CreatedAt time.Time
}
```

### 4.2 注册流程

```
POST /register {"username": "alice", "password": "123456"}
  → UserHandler.Register()
    → UserService.Register()
      1. 查用户名是否已存在（WHERE username = ?）
      2. 校验长度（用户名 ≥ 2，密码 ≥ 6）
      3. bcrypt.GenerateFromPassword() 生成密文
      4. db.Create(&user) 写入 users 表
    ← 返回创建的用户（不含 password 字段）
```

### 4.3 登录流程

```
POST /login {"username": "alice", "password": "123456"}
  → UserHandler.Login()
    → UserService.Login()
      1. 查用户（WHERE username = ?）
      2. bcrypt.CompareHashAndPassword() 验证密码
    ← 返回用户对象
    → middleware.GenerateToken(user.ID, user.Username)
      1. 构建 Claims {UserID, UserName, ExpiresAt: now+24h, Issuer}
      2. jwt.NewWithClaims(HS256, claims)
      3. token.SignedString(jwtSecret)
    ← 返回 JWT token
```

### 4.4 JWT 鉴权

WebSocket 连接时从 URL query 取 token：
```
ws://localhost:8080/ws?token=eyJhbGciOi...
  → middleware.ParseToken(token)
    1. jwt.ParseWithClaims() 验证签名 + 有效期
    2. 检查算法必须是 HMAC（防降级攻击）
    3. 返回 Claims {UserID, UserName}
```

### 4.5 bcrypt 密码存储

```
用户密码 "123456"
  → bcrypt.GenerateFromPassword(password, cost=10)
  → "$2a$10$...随机盐...密文..."

登录验证：
  → bcrypt.CompareHashAndPassword(密文, "123456")
  → true/false
```

**为什么用 bcrypt 而非 MD5/SHA256**：
- bcrypt 自带随机 salt，相同密码产生不同密文
- bcrypt 是慢哈希（cost=10 约 100ms），暴力破解效率极低
- SHA256 是快哈希，GPU 每秒可算数十亿次

---

## 5. 模块二：单聊消息

### 涉及文件
`internal/ws/client.go` `internal/ws/hub.go` `internal/service/message_service.go` `internal/model/message.go`

### 5.1 数据模型

```go
// internal/model/message.go
type Message struct {
    ID        uint      `gorm:"primaryKey"`
    FromID    uint      `gorm:"index;not null"`       // 发送者
    ToID      uint      `gorm:"index;not null"`       // 接收者
    Content   string    `gorm:"type:text;not null"`    // 消息内容
    IsRead    bool      `gorm:"default:false"`         // 已读/未读
    CreatedAt time.Time
}
```

### 5.2 WebSocket 连接建立

```
浏览器连接 ws://localhost:8080/ws?token=xxx
  → handleWebSocket()  // internal/router/router.go
    1. 解析 JWT 拿到 userID + username
    2. HTTP Upgrade → WebSocket
    3. ws.NewClient(userID, username, conn, ...)
       - 创建 Client 结构体
       - Send channel 容量 256（缓冲待发消息）
    4. hub.Register(username, client)
       - clients.Store(username, client)
       - Redis SADD + SET（在线状态）
    5. 拉取离线消息 → 逐条推送 → 标记已读
    6. go client.WritePump()  // 写协程
    7. go client.ReadPump(hub) // 读协程
```

### 5.3 消息发送 — 完整链路

**A 给 B 发 "Hello"**：

```
浏览器 A 发送 JSON → WebSocket
  → Client.ReadPump()
    1. 解析 JSON 得到 Message{To:"B", Content:"Hello"}
    2. 设置 From="A", Time=now()
    3. 校验：To 非空、To ≠ 自己
    4. hub.SendToUser("B", jsonData)
         ↓
    5. clients.Load("B") → 找到 B 的 Client
    6. B.Client.Send <- jsonData    // 写入 B 的发送通道
         ↓
    B 的 Client.WritePump()
    7. conn.WriteMessage(jsonData)  // 推送到 B 的浏览器
```

**同时异步落库**：
```go
// 在线：is_read=true
go grpc.ChatClient.SendMessage(ctx, &pb.SendMessageReq{
    FromId: A.ID, ToId: B.ID, Content: "Hello", IsRead: true,
})

// 离线：is_read=false
go grpc.ChatClient.SendMessage(ctx, &pb.SendMessageReq{
    FromId: A.ID, ToId: B.ID, Content: "Hello", IsRead: false,
})
```

### 5.4 离线消息处理

**B 不在线时**：
1. `hub.SendToUser("B", data)` 返回 false
2. 查 B 的用户 ID（`UserService.GetUserByUsername`）
3. gRPC 落库，`is_read=false`
4. 给 A 返回 "对方不在线，消息已离线保存"

**B 上线时**：
```go
// handleWebSocket() 中
unreadMsgs := msgService.GetUnreadMessages(B.ID)  // WHERE to_id=B AND is_read=false
for _, msg := range unreadMsgs {
    client.Send <- msg  // 逐条推送
    msgService.MarkAsRead(msg.ID)
}
```

### 5.5 异步落库的 Channel 设计

```go
// internal/service/message_service.go
type MessageService struct {
    saveChan chan model.Message  // 容量 100 的缓冲通道
}

func (s *MessageService) SaveMessage(msg model.Message) {
    select {
    case s.saveChan <- msg:     // 非阻塞写入
    default:
        logger.L.Warn("通道满，丢弃")  // 满了丢弃
    }
}

func (s *MessageService) saveWorker() {
    for msg := range s.saveChan {
        db.Create(&msg)  // 单协程串行写库，保证 FIFO 顺序
    }
}
```

**设计目的**：不让 MySQL 写入阻塞 WebSocket 实时转发。保证消息到达的时序。

---

## 6. 模块三：群聊房间

### 涉及文件
`internal/model/room.go` `internal/service/room_service.go` `internal/ws/hub.go`（Hub 房间方法）`internal/ws/client.go`（ReadPump 房间消息处理）

### 6.1 数据模型

```go
// rooms 表
type Room struct {
    ID        uint
    Name      string    `gorm:"uniqueIndex"`  // 房间名唯一
    CreatedBy uint      // 创建者 ID
    CreatedAt time.Time
}

// room_members 表（多对多关系）
type RoomMember struct {
    ID       uint
    RoomID   uint      `gorm:"index"`
    UserID   uint      `gorm:"index"`
    JoinedAt time.Time
}

// room_messages 表
type RoomMessage struct {
    ID        uint
    RoomID    uint      `gorm:"index"`
    FromID    uint      `gorm:"index"`
    Content   string    `gorm:"type:text"`
    CreatedAt time.Time
}
```

### 6.2 房间管理

| 功能 | 前端命令 | Hub 方法 | 持久化 |
|------|---------|---------|--------|
| 创建房间 | `/create 技术群` | `JoinRoom` | `rooms` + `room_members` |
| 加入房间 | `/join 技术群` | `JoinRoom` | `room_members` |
| 离开房间 | `/leave 技术群` | `LeaveRoom` | 删 `room_members` 记录 |
| 我的房间 | `/rooms` | — | JOIN 查询 |

### 6.3 群聊消息广播

**A 在房间 #tech 发 "开会了"**：

```
浏览器发送 {"to":"#tech","content":"开会了"}
  → ReadPump 检测 to 以 "#" 开头 → 进入群聊分支
    1. RoomService.GetRoomByName("tech") 验证房间存在
    2. hub.BroadcastToRoom("tech", "A", jsonData)
         ↓
    3. rooms.Load("tech") → 获取房间成员表 (sync.Map)
    4. 遍历成员：如果 username ≠ "A"：
        hub.SendToUser(username, jsonData)    // 推送给成员
    5. 异步 SaveRoomMessage() → room_messages 表
```

**Hub 数据结构**：
```go
type Hub struct {
    clients sync.Map  // key: username → *Client
    rooms   sync.Map  // key: roomName → *sync.Map[username]struct{}
}
```

- `rooms` 的 value 也是 `sync.Map`，因为房间成员在高频变化（用户进出）
- 用户下线时 `Unregister` 会遍历所有房间删除该用户

### 6.4 命令处理

```
/online              → hub.OnlineUsers() → Redis SMEMBERS → 在线列表
/rooms               → roomService.GetUserRooms(userID) → 我的房间列表
/create <name>       → roomService.CreateRoom(name, userID) → hub.JoinRoom → 自动加入
/join <name>         → roomService.GetRoomByName → 验证存在 → roomService.JoinRoom → hub.JoinRoom
/leave <name>        → roomService.LeaveRoom → hub.LeaveRoom → 广播离开消息
```

全部命令处理在 `hub.HandleRoomCommand()` 中（`internal/ws/hub.go:127`）。

---

## 7. 模块四：在线状态管理

### 涉及文件
`internal/service/online_service.go`

### 7.1 两种 Redis 数据结构

| 结构 | Key | 用途 | TTL |
|------|-----|------|-----|
| **Set** | `online_users` | 存储在线用户名，`SMEMBERS` 获取列表 | 无（手动管理） |
| **String** | `user:{name}:online` | 单用户在线标记，心跳续期 | 60 秒 |

### 7.2 为什么用两种结构

- Set 用于查"所有在线用户"（`/online` 命令），但 Set 不能给**单个元素**设 TTL
- String + TTL 实现心跳机制：60 秒无续期自动过期
- 两者配合：Set 做索引（SADD/SREM），String 做心跳（SET + EXPIRE）

### 7.3 心跳流程

```
客户端每 20s 发 {"type":"ping"}
  → ReadPump 收到 → 返回 {"type":"pong"}
  → service.RefreshUserOnline(username)
    → EXPIRE user:{name}:online 60s  // 续期
```

如果客户端断开（60s 无心跳）→ Redis key 自动过期 → 但 Set 不会自动清除（需手动 SREM）。

`/online` 命令只查 Set，所以过期用户不会被列出来（改进点：可用 Sorted Set 按时间戳排序定期清理）。

### 7.4 生命周期

```
上线：hub.Register()
  → SADD online_users username
  → SET user:username:online 1 EX 60

心跳：RefreshUserOnline()
  → EXPIRE user:username:online 60

下线：hub.Unregister()
  → SREM online_users username
  → DEL user:username:online
```

---

## 8. 模块五：gRPC 内部通信

### 涉及文件
`internal/grpc/server.go` `internal/grpc/client.go` `proto/chat.proto` `proto/chat/chat.pb.go` `proto/chat/chat_grpc.pb.go`

### 8.1 为什么用 gRPC

项目里 HTTP REST 负责前端交互（登录/注册/历史查询），gRPC 负责内部服务通信（消息落库）。虽然当前在同一进程内运行，但架构上**预留了微服务拆分的能力**。

### 8.2 Proto 定义

```protobuf
// proto/chat.proto
service ChatService {
    rpc SendMessage (SendMessageReq) returns (SendMessageResp);
    rpc GetHistory (GetHistoryReq) returns (GetHistoryResp);
}

message SendMessageReq {
    uint64 from_id = 1;
    uint64 to_id   = 2;
    string content = 3;
    bool   is_read = 4;
}
```

### 8.3 调用链

```
WebSocket ReadPump 中：
  grpc.ChatClient.SendMessage(ctx, &pb.SendMessageReq{...})
    ↓ (HTTP/2, Protobuf 二进制序列化)
  gRPC Server (端口 50051)
    → ChatServer.SendMessage()
      → MessageService.SaveMessage(msg)
        → saveChan <- msg  (异步 channel)
          → saveWorker() → db.Create(&msg)
    ← SendMessageResp{Success: true}
```

### 8.4 gRPC vs HTTP JSON

| | gRPC + Protobuf | HTTP + JSON |
|---|---|---|
| 序列化格式 | 二进制 | 文本 |
| 数据体积 | 约 JSON 的 1/3 | 基准 |
| 解析速度 | 快 3-5 倍 | 基准 |
| Schema | .proto 编译期检查 | 无强制约束 |
| 传输协议 | HTTP/2 多路复用 | HTTP/1.1 |
| 浏览器支持 | 需要 gRPC-Web | 原生支持 |

---

## 9. 模块六：配置管理

### 涉及文件
`config/config.go` `config/config.yaml`

### 9.1 设计思路

```
config.yaml (默认值，开发环境)
    │
    ▼ Viper 解析
Config 结构体 (类型安全)
    │
    ▼ 环境变量覆盖 (Docker 部署时传入)
最终配置
```

### 9.2 Config 结构体

```go
type Config struct {
    Server ServerConfig    // port, grpc_port, shutdown_timeout
    MySQL  MySQLConfig     // host, port, user, password, database, 连接池参数
    Redis  RedisConfig     // host, port, password, db
    JWT    JWTConfig       // secret, expire_hours
    Log    LogConfig       // level, format
}
```

### 9.3 环境变量覆盖

```go
if env := v.GetString("MYSQL_HOST"); env != "" {
    cfg.MySQL.Host = env  // 环境变量优先于 config.yaml
}
```

Docker 部署时通过 `docker-compose.yml` 的 `environment` 传入：
```yaml
environment:
  MYSQL_HOST: mysql       # 容器名，替代 127.0.0.1
  REDIS_HOST: redis
```

---

## 10. 模块七：结构化日志

### 涉及文件
`internal/logger/logger.go`

### 10.1 设计

```go
var L *zap.SugaredLogger  // 全局 logger

func Init(level, format string) {
    // 根据配置创建 Zap Logger
    // console 格式：彩色输出 + 开发友好
    // json 格式：生产环境，便于日志采集
}
```

### 10.2 使用方式

```go
logger.L.Infow("用户上线", "user", username)          // 结构化键值对
logger.L.Errorw("落库失败", "error", err, "msgID", id)
logger.L.Fatalw("启动失败", "error", err)              // Fatal = 日志 + os.Exit(1)
```

全项目共 30+ 处日志调用，分布在 `main.go`、`ws/`、`router/`、`service/`、`config/` 等 7 个文件中。

### 10.3 Zap 的优势

- **高性能**：零内存分配的设计，比标准库 `log` 快 10 倍以上
- **结构化**：支持键值对，方便日志采集系统（如 ELK）索引
- **分级**：debug / info / warn / error / fatal，可配置输出级别
- **双格式**：开发用 console（带颜色），生产用 JSON

---

## 11. 模块八：优雅关闭

### 代码位置
`main.go:85-116`

### 流程

```
收到 SIGINT/SIGTERM
  ↓
1. ctx, cancel := context.WithTimeout(30s)
2. srv.Shutdown(ctx)
   → 停止接收新 HTTP 请求
   → 等待现有 HTTP 请求处理完成
3. hub.Shutdown()
   → 遍历所有 WebSocket 连接，逐个 conn.Close()
4. gRPCServer.GracefulStop()
   → 等待所有 inflight RPC 完成
5. config.CloseDB()
   → sqlDB.Close() 释放连接池
6. config.CloseRedis()
   → rdb.Close()
```

**为什么必须按这个顺序**：
- 先关 HTTP → 避免新的 WebSocket 升级
- 再关 WebSocket → 确保前端收到 onclose 通知
- 后关 gRPC → 等待进行中的落库完成
- 最后关 DB/Redis → 确保所有写入已 commit

---

## 12. 前端架构

### 文件结构
```
public/
├── login.html          # 登录/注册页
├── index.html          # 聊天主界面
└── static/
    └── app.js          # 全部前端逻辑（约 250 行）
```

### 12.1 登录页（login.html）

- 登录/注册切换（同一个表单）
- 注册成功自动切回登录
- 登录后 JWT token 存入 `localStorage`，跳转主页

### 12.2 聊天主界面（index.html）

布局：**三栏**
```
┌──────────────────────────────────────┐
│  Header：当前用户 + 退出按钮           │
├────────┬─────────────────────────────┤
│ 侧边栏  │       聊天区                 │
│        │  chatTarget（私聊/群聊）      │
│ 在线用户│  messages（消息气泡）         │
│ ────── │                             │
│ 群聊房间│                             │
│ 创建/加入│                            │
│ 提示信息│                             │
├────────┴─────────────────────────────┤
│  对方用户名 | 消息输入框 | 发送 | 历史  │
└──────────────────────────────────────┘
```

### 12.3 app.js 核心逻辑

```javascript
// WebSocket 生命周期
connectWebSocket() {
    ws = new WebSocket("ws://localhost:8080/ws?token=" + token)
    ws.onopen   = () => { 启动心跳(20s) + 刷新在线列表(10s) + 拉取房间列表 }
    ws.onmessage = (event) => { 解析 JSON → 渲染消息/在线列表/房间列表 }
    ws.onclose  = () => { 清理定时器 }
}

// 发送消息
sendMsg() {
    ws.send(JSON.stringify({ to: target, content: content }))
    appendChatMessage(currentUser, content, now)  // 立即显示自己发的
}

// 群聊
createRoom() → ws.send({content: "/create " + name})
joinRoom()  → ws.send({content: "/join " + name})
```

---

## 13. 数据库表设计

### users 表
| 列 | 类型 | 说明 |
|----|------|------|
| id | INT PK | 自增主键 |
| username | VARCHAR(64) UNIQUE | 用户名 |
| password | VARCHAR(255) | bcrypt 密文 |
| created_at | DATETIME | 注册时间 |

### messages 表（单聊）
| 列 | 类型 | 说明 |
|----|------|------|
| id | INT PK | 消息 ID |
| from_id | INT INDEX | 发送者 ID |
| to_id | INT INDEX | 接收者 ID |
| content | TEXT | 消息内容 |
| is_read | BOOL DEFAULT false | 是否已读 |
| created_at | DATETIME | 发送时间 |

查询历史：`WHERE (from_id=A AND to_id=B) OR (from_id=B AND to_id=A)`

### rooms 表
| 列 | 类型 | 说明 |
|----|------|------|
| id | INT PK | 房间 ID |
| name | VARCHAR(64) UNIQUE | 房间名 |
| created_by | INT | 创建者 ID |
| created_at | DATETIME | 创建时间 |

### room_members 表
| 列 | 类型 | 说明 |
|----|------|------|
| id | INT PK | |
| room_id | INT INDEX | 房间 ID |
| user_id | INT INDEX | 用户 ID |
| joined_at | DATETIME | 加入时间 |

### room_messages 表
| 列 | 类型 | 说明 |
|----|------|------|
| id | INT PK | |
| room_id | INT INDEX | 房间 ID |
| from_id | INT INDEX | 发送者 ID |
| content | TEXT | 消息内容 |
| created_at | DATETIME | 发送时间 |

---

## 14. Docker 部署

### docker-compose.yml

三个服务：
```yaml
mysql:
  image: mysql:8.0
  healthcheck: mysqladmin ping    # 就绪检查
redis:
  image: redis:7-alpine
  healthcheck: redis-cli ping
app:
  build: .
  depends_on:
    mysql: { condition: service_healthy }   # 等 MySQL 健康后才启动
    redis: { condition: service_healthy }
```

### Dockerfile（多阶段构建）

```
阶段1 (builder): golang:1.25-alpine
  → go mod download
  → go build -ldflags="-s -w"    # -s -w 去除调试信息，减小二进制
  
阶段2 (runtime): alpine:3.21
  → 只复制编译好的二进制 + config + public
  → 最终镜像仅约 30MB
```

---

## 15. 压测工具

### benchmark/main.go

三阶段测试（500 并发连接）：

| 阶段 | 内容 | 指标 |
|------|------|------|
| 阶段一 | 建立 500 个 WebSocket 连接 | 成功率、总耗时 |
| 阶段二 | 60s 心跳保活 | 异常断开数 |
| 阶段三 | 1000 条消息发送/接收 | 平均延迟、P99 延迟 |

预期结果：500 连接 100% 成功，平均延迟 < 5ms。

---

## 16. 完整数据流 Walkthrough

以一次完整的用户旅程为例：

### Alice 注册并登录
```
1. POST /register {"username":"alice","password":"123456"}
   → bcrypt 加密 → INSERT INTO users → 返回成功

2. POST /login
   → 查 users 表 → 验 bcrypt → 生成 JWT → 返回 token

3. 浏览器存储 token，跳转到 /
```

### Alice 连接 WebSocket
```
4. ws://localhost:8080/ws?token=xxx
   → 解析 JWT → HTTP Upgrade → 创建 Client
   → hub.Register("alice", client)
   → Redis SADD + SET
   → 拉取离线消息（如有）
   → go WritePump() + go ReadPump()
```

### Alice 给 Bob 发消息
```
5. Alice 输入 "你好" → 发给 Bob
   → ReadPump 解析 → hub.SendToUser("Bob", data)
   → 找到 Bob 的 Client → 写入 Bob.Send channel
   → Bob 的 WritePump → conn.WriteMessage → Bob 看到消息
   → 同时 goroutine: gRPC SendMessage(is_read=true) → MySQL
```

### Alice 创建群聊
```
6. Alice 发送 /create 技术群
   → hub.HandleRoomCommand → RoomService.CreateRoom
   → INSERT rooms + room_members
   → hub.JoinRoom("技术群", "alice")
   → 返回 "房间 技术群 创建成功"
```

### Alice 在群里发消息
```
7. Alice 发送 {"to":"#技术群","content":"开会"}
   → ReadPump 检测 # 前缀 → 群聊分支
   → RoomService.GetRoomByName → 验证存在
   → hub.BroadcastToRoom("技术群", "alice", data)
     → 遍历成员（跳过 alice）
     → 推送给 Bob、Charlie...
   → 异步 SaveRoomMessage → room_messages 表
```

### Alice 退出
```
8. Ctrl+C → SIGTERM
   → srv.Shutdown（停 HTTP）
   → hub.Shutdown（关所有 WS 连接）
   → gRPCServer.GracefulStop
   → CloseDB + CloseRedis
   → 退出
```

---

> 每一行代码的文件路径和行号都可以在项目中直接定位。建议结合 IDE 边看代码边读本文，效率最高。
