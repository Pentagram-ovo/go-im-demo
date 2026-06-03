# Go IM Demo

基于 Go 语言构建的高性能即时通讯系统，支持单聊、群聊、消息持久化、敏感词过滤、限流保护等生产级特性，Docker Compose 一键部署。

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
            │  - 令牌桶限流       │
            │  - CORS             │
            │  - DFA 敏感词过滤   │
            └────────────────────┘
```

## 功能特性

- **用户系统**：注册、登录、JWT 认证、bcrypt 密码加密
- **单聊**：实时点对点消息，离线消息自动保存，上线自动推送
- **群聊**：创建/加入/离开房间，房间内消息广播，消息持久化到 MySQL
- **在线状态**：基于 Redis 的在线用户管理，心跳保活（60s TTL）
- **敏感词过滤**：基于 DFA 有限状态自动机，支持自定义词库扩展
- **限流保护**：令牌桶算法，全局限流 + 单 IP 限流 + 注册/登录独立限流
- **结构化日志**：Zap 高性能日志，支持 console/JSON 双格式，可配置日志级别
- **优雅关闭**：SIGINT/SIGTERM 信号处理，HTTP → WebSocket → gRPC → DB/Redis 依次安全释放
- **容器化部署**：Docker 多阶段构建，docker-compose 健康检查 + 服务依赖编排
- **压测工具**：内置 500 并发 WebSocket 压测，支持连接/心跳/端到端延迟三阶段测试

---

## 快速开始

### Docker Compose（推荐）

```bash
docker-compose up -d
```

访问 http://localhost:8080

### 本地开发

前置条件：Go 1.23+、MySQL 8.0+、Redis 7+

```bash
# 1. 创建数据库
mysql -u root -p -e "CREATE DATABASE IF NOT EXISTS im"

# 2. 修改 config/config.yaml 中的 MySQL/Redis 连接地址

# 3. 启动
go run main.go
```

### 运行压测

```bash
cd benchmark
go run main.go
```

压测结果示例：
```
目标并发用户数:                  500
成功建立连接数:                  500 (100.0%)
连接建立总耗时:                  5.2s
心跳测试时长:                    60s
连接异常/断开数:                 0
延迟测试消息数:                  1000
端到端平均延迟:                  3.42 ms
端到端最小延迟:                  1.21 ms
端到端最大延迟:                  28.67 ms
```

---

## API 文档

### HTTP REST

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/register` | 用户注册 `{"username":"","password":""}` |
| POST | `/login` | 用户登录，返回 JWT token |
| GET | `/messages?token=&peer_name=&page=1&size=30` | 获取历史消息 |

### WebSocket

连接：`ws://localhost:8080/ws?token=<JWT_TOKEN>`

**单聊消息**：
```json
{"to": "alice", "content": "Hello"}
```

**群聊命令**：
```
/create <房间名>   - 创建并加入房间
/join <房间名>     - 加入已有房间
/leave <房间名>    - 离开房间
/rooms            - 查看我的房间列表
/online           - 查看在线用户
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
| mysql.host/port/user/password/database | 数据库连接 | 127.0.0.1:3306 |
| redis.host/port | Redis 连接 | 192.168.18.132:6379 |
| jwt.secret | JWT 签名密钥 | (开发默认值) |
| log.level | 日志级别 (debug/info/warn/error) | debug |
| log.format | 日志格式 (console/json) | console |
| rate_limit.enabled | 是否启用限流 | true |
| rate_limit.global_rps | 全局每秒请求限制 | 100 |
| rate_limit.per_ip_rps | 单IP每秒请求限制 | 20 |

---

## 项目结构

```
go-im-demo/
├── main.go                    # 入口，服务编排 + 优雅关闭
├── config/
│   ├── config.yaml            # 默认配置
│   ├── config.go              # Viper 配置加载器
│   ├── db.go                  # MySQL 初始化 + 连接池
│   ├── redis.go               # Redis 初始化
│   └── sensitive_words.txt    # 敏感词库
├── internal/
│   ├── api/                   # HTTP Handler
│   ├── filter/                # DFA 敏感词过滤器
│   ├── grpc/                  # gRPC Server + Client
│   ├── logger/                # Zap 结构化日志
│   ├── middleware/            # JWT、CORS、限流、bcrypt
│   ├── model/                 # User / Message / Room 数据模型
│   ├── router/                # Gin 路由 + WebSocket 升级
│   ├── service/               # 业务服务层
│   └── ws/                    # WebSocket Hub + Client (单聊/群聊)
├── proto/                     # Protobuf 定义
├── public/                    # 前端静态文件 (登录/注册/聊天UI)
├── benchmark/                 # 并发压测工具
├── Dockerfile                 # 多阶段构建
├── docker-compose.yml         # 服务编排 (MySQL + Redis + App)
└── README.md
```

---

## License

MIT
