# Go IM Demo

基于 Go 语言构建的高性能即时通讯系统，支持单聊、群聊、消息持久化等生产级特性，Docker Compose 一键部署。

---

## 技术栈

| 层次 | 技术 |
|------|------|
| Web 框架 | Gin |
| 实时通信 | Gorilla WebSocket |
| 数据库 | MySQL 8.0 + GORM |
| 缓存 | Redis 7 |
| 认证 | JWT + bcrypt |
| RPC | gRPC (Protobuf) |
| 日志 | Zap (结构化日志) |
| 配置 | Viper (YAML + 环境变量覆盖) |
| 容器化 | Docker + Docker Compose |

## 架构概览

```
┌──────────┐     WebSocket      ┌──────────────┐
│  前端     │ ◄───────────────► │  Gin HTTP    │
│ (HTML/JS) │                    │  Server      │
└──────────┘                    │  :8080       │
                                │              │
                    ┌──────────►│  WebSocket   │◄──── Redis
                    │           │  Hub         │     (在线状态)
                    │           │  (单聊+群聊)  │
                    │           └──────┬───────┘
                    │                  │
                    │           ┌──────▼───────┐
                    │           │  gRPC Client │
                    │           └──────┬───────┘
                    │                  │
                    │           ┌──────▼───────┐
                    │           │  gRPC Server │
                    │           │  :50051      │
                    │           │  消息落库     │──► MySQL
                    │           │  历史查询     │
                    │           └──────────────┘
                    │
            ┌───────┴────────────┐
            │  Middleware         │
            │  - JWT 认证         │
            │  - CORS             │
            └────────────────────┘
```

## 功能特性

- **用户系统**：注册、登录、JWT 认证、bcrypt 密码加密
- **单聊**：实时点对点消息，离线消息自动保存，上线自动推送
- **群聊**：创建/加入/离开房间，支持公开与私密（密码）房间，房间内消息广播，消息持久化到 MySQL
- **前端体验**：弹窗创建/加入房间（公开/私密密码两步流程）、私聊/群聊右上角退出、群聊历史一键查看与“暂无聊天记录”空态、消息时间按当天/跨天显示且不带秒
- **在线状态**：基于 Redis 的在线用户管理，心跳续期（60s TTL，到期自动视为离线）
- **连接治理**：WebSocket 协议层 Ping/Pong + 读超时（60s ReadDeadline）自动回收僵尸连接；发送队列满自动下线慢客户端，避免单个慢用户阻塞群聊广播
- **结构化日志**：Zap 高性能日志，支持 console/JSON 双格式，可配置日志级别
- **优雅关闭**：SIGINT/SIGTERM 信号处理，HTTP → WebSocket → gRPC → DB/Redis 依次安全释放
- **容器化部署**：Docker 多阶段构建，docker-compose 健康检查 + 服务依赖编排
- **压测工具**：内置 500 并发 WebSocket 压测，支持连接/心跳/端到端延迟三阶段测试

---

## 快速开始

### Docker Compose（推荐）

```bash
docker compose up -d --build
```

访问 http://localhost:8080

端口映射：

| 端口 | 服务 | 说明 |
|------|------|------|
| 8080 | HTTP / WebSocket | 前端页面 + 聊天接口 |
| 50051 | gRPC | 内部消息落库 / 历史查询 |
| 3307 | MySQL | 宿主机访问端口（容器内为 3306） |
| 6379 | Redis | 在线状态缓存 |

> 代码有改动时需加 `--build` 重新构建镜像；若容器未更新可加 `--force-recreate`：
> `docker compose up -d --build --force-recreate`

### 本地开发

前置条件：Go 1.25+、MySQL 8.0+、Redis 7+

```bash
# 1. 创建数据库
mysql -u root -p -e "CREATE DATABASE IF NOT EXISTS im"

# 2. 修改 config/config.yaml 中的 MySQL/Redis 连接地址

# 3. 启动
go run main.go
```

### 运行压测（一键脚本，可复现）

```powershell
powershell -ExecutionPolicy Bypass -File benchmark\run-benchmark.ps1
```

脚本会自动完成：构建并启动 Docker 服务 → 等待就绪 → 在共享 `im-app` 网络命名空间的容器内运行 500 并发压测（连接/心跳/延迟三阶段，约 2 分钟）。

也可手动执行（需服务已启动）：

```bash
cd benchmark
go run main.go                 # 默认连接 localhost:8080
IM_SERVER=app:8080 go run main.go   # 通过环境变量指定目标地址（容器内/跨机）
```

> 压测会自动注册 500 个测试用户并建立 WebSocket 连接；用 `IM_SERVER` 环境变量可指定服务地址。

最近一次压测结果（2026-08-27，最新代码，容器内回环直连）：
```
目标并发用户数:                  500
成功建立连接数:                  500 (100.0%)
连接建立总耗时:                  197.995 ms
心跳测试时长:                    1m0s
连接异常/断开数:                 0
延迟测试消息数:                  1000
端到端平均延迟:                  0.41 ms
端到端最小延迟:                  0.15 ms
端到端最大延迟:                  10.12 ms
```

---

## API 文档

### HTTP REST

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/register` | 用户注册 `{"username":"","password":""}` |
| POST | `/login` | 用户登录，返回 JWT token |
| GET | `/messages?token=&peer_name=&page=1&size=30` | 获取私聊历史消息 |
| GET | `/room/messages?token=&room_name=&page=1&size=30` | 获取群聊历史消息（需已加入房间） |

### WebSocket

连接：`ws://localhost:8080/ws?token=<JWT_TOKEN>`

**心跳与连接保活**：采用 WebSocket 协议层 Ping/Pong——服务端每 54s 下发 Ping 帧，浏览器自动回 Pong；服务端每次收到数据/Pong 即刷新 60s 读超时（ReadDeadline），超时未收到任何数据则判定连接死亡并触发下线清理（回收僵尸连接）。同时向后兼容旧客户端 `{"type":"ping"}` JSON 心跳（回复 pong 并刷新 Redis 在线状态 TTL）。慢客户端（单连接发送队列 256 满）会被自动踢下线，避免阻塞发送方与群聊广播。

**单聊消息**：
```json
{"to": "alice", "content": "Hello"}
```

**群聊命令**：
```
/create <房间名>          - 创建公开房间并加入
/create <房间名>|<密码>    - 创建私密房间并加入
/join <房间名>            - 加入公开房间；私密房间会提示输入密码
/join <房间名>|<密码>      - 加入私密房间（需输入正确密码）
/leave <房间名>           - 离开房间
/roomsall                - 查看所有房间（含私密房间标记）
/online                  - 查看在线用户
```

**群聊消息**：发送目标填写 `#房间名`（如 `#general`），消息广播至房间所有在线成员。

### gRPC

```protobuf
service ChatService {
  rpc SendMessage (SendMessageReq) returns (SendMessageResp);
  rpc GetHistory (GetHistoryReq) returns (GetHistoryResp);
}
```

端口：`50051`

---

## 配置说明

配置文件：`config/config.yaml`，所有配置均支持环境变量覆盖。

| 配置项 | 说明 | 默认值 |
|--------|------|--------|
| server.port | HTTP 端口 | 8080 |
| server.grpc_port | gRPC 端口 | 50051 |
| server.read_timeout / write_timeout | HTTP 读写超时 | 10s / 10s |
| server.shutdown_timeout | 优雅关闭超时 | 30s |
| mysql.host/port/user/password/database | 数据库连接 | 127.0.0.1:3306 |
| mysql.max_idle_conns / max_open_conns | 连接池 | 10 / 100 |
| redis.host/port | Redis 连接 | 192.168.18.132:6379 |
| jwt.secret | JWT 签名密钥 | (开发默认值) |
| jwt.expire_hours | JWT 有效期 | 24 |
| log.level | 日志级别 (debug/info/warn/error) | debug |
| log.format | 日志格式 (console/json) | console |

> Docker 部署下由 compose 注入 `MYSQL_HOST/PORT`、`REDIS_HOST/PORT` 等环境变量覆盖，无需修改 config.yaml；宿主机连接容器内 MySQL 请使用端口 3307。

---

## 项目结构

```
go-im-demo/
├── main.go                    # 入口，服务编排 + 优雅关闭
├── go.mod                     # 模块依赖声明
├── config/
│   ├── config.yaml            # 默认配置
│   ├── config.go              # Viper 配置加载器
│   ├── db.go                  # MySQL 初始化 + 连接池
│   └── redis.go               # Redis 初始化
├── internal/
│   ├── api/                   # HTTP Handler
│   ├── grpc/                  # gRPC Server + Client
│   ├── logger/                # Zap 结构化日志
│   ├── middleware/            # JWT、CORS、bcrypt
│   ├── model/                 # User / Message / Room 数据模型
│   ├── router/                # Gin 路由 + WebSocket 升级
│   ├── service/               # 业务服务层
│   └── ws/                    # WebSocket Hub + Client (单聊/群聊)
├── proto/                     # Protobuf 定义
├── public/                    # 前端静态文件 (登录/注册/聊天UI)
├── benchmark/                 # 并发压测工具 (main.go + run-benchmark.ps1 一键脚本)
├── Dockerfile                 # 多阶段构建
├── docker-compose.yml         # 服务编排 (MySQL + Redis + App)
└── README.md
```

---

## License

MIT
