# go-im-demo 面试深度追问手册

> 基于简历技术栈（Go、Gin、WebSocket、gRPC、Protobuf、MySQL、Redis、JWT、Zap、Docker）与项目实际代码梳理。

---

## 提问概率：极高（几乎必问）

### 1. WebSocket 连接是怎么管理的？Hub 模式的设计思路？

**答**：`internal/ws/hub.go` 中 Hub 作为全局单例的连接管理中心，维护两张 `sync.Map`：

- `clients` — `用户名 → *Client`，用于单聊消息的 O(1) 路由查找
- `rooms` — `房间名 → sync.Map[用户名]`，用于群聊广播

选 `sync.Map` 而非 `map + RWMutex` 的原因：WebSocket 场景是"读多写多"——用户频繁上下线（写）的同时消息也在高频转发（读）。`sync.Map` 内部对 key 稳定的并发读写做了优化，用空间换时间，避免全局锁成为瓶颈。

**Hub 的职责边界**：只做在线连接管理（注册/注销/查找/房间广播），不关心消息内容和业务逻辑（消息校验、敏感词、落库都在 Client 的 ReadPump 中完成）。

---

### 2. 消息是怎么从 A 送到 B 的？完整链路是什么？

**答**：以 A 给 B 发一条单聊消息为例：

```
A 的浏览器 → WebSocket → A 的 Client.ReadPump
  → 解析 JSON → 校验（敏感词/目标用户/内容）
  → hub.SendToUser("B", jsonData)
  → 查 clients 表，找到 B 的 Client
  → 写 B.Client.Send channel
  → B.Client.WritePump 从 channel 读出 → conn.WriteMessage → B 的浏览器
```

**同时异步落库**：无论 B 是否在线，都会启动 goroutine 通过 gRPC 调用 `SendMessage` 将消息写入 MySQL。

**B 离线时**：`hub.SendToUser` 返回 false → 查 B 的用户 ID → gRPC 落库时 `is_read=false` → B 下次上线时 `GetUnreadMessages` 拉取并推送。

---

### 3. 为什么用 sync.Map？和普通 map + sync.RWMutex 对比？

**答**：`sync.Map` 适用"key 相对稳定、写入一次读取多次"或"多个 goroutine 操作不相交的 key 集合"的场景。在 Hub 中：

- 用户上线后 key（用户名）长期不变，期间大量读（消息转发查 GetClient）
- 不同用户的操作（A 上线、B 下线）作用于不同 key，`sync.Map` 减少锁竞争

普通 `map + RWMutex`：写锁会阻塞所有读，用户频繁上下线时读操作被拖垮。

**实际取舍**：`sync.Map` 的 `Range` 遍历性能不如普通 map，但在本项目规模下（单机 500 并发）完全够用。如果上万个连接，会考虑分片 map（sharded map）。

---

### 4. 离线消息怎么保证不丢？消息可靠性怎么做的？

**答**：分两层保障：

- **在线发送**：直接推送给接收方，同时异步 gRPC 落库（`is_read=true`）。落库失败有 zap 日志记录。
- **离线消息**：落库时 `is_read=false`，接收方上线后在 `handleWebSocket` 中拉取未读消息（`GetUnreadMessages`），推送后逐条 `MarkAsRead`。

**当前局限性（面试实话实说）**：
- `SaveMessage` 走的是 buffered channel（容量 100），channel 满会丢弃并打 warn 日志。这是异步削峰的设计，极端情况下会丢消息。
- 没有 ACK（消息确认）机制，WebSocket 发送后不等待对方确认。
- 改进方向：引入消息队列（如 Redis Stream 或 RabbitMQ）做可靠投递 + 重试。

---

### 5. JWT 认证流程是怎样的？token 安全性怎么保证？

**答**：流程在 `internal/middleware/jwt.go`：

- **签发**：登录时 `GenerateToken(userID, username)`，HS256 签名，24h 过期，包含 JWT ID（防重放攻击的基础）
- **验证**：WebSocket 连接时从 URL query 取 token，`ParseToken` 解析 Claims，验证签名算法必须是 HS256（防降级攻击）
- **密码存储**：bcrypt 加盐哈希（`middleware/bcrypt.go`），不可逆

**生产环境注意**：开发环境有 fallback secret `dev_default_secret_987654321`，生产环境必须通过环境变量 `JWT_SECRET_KEY` 注入。代码里在 `config.yaml` 中有注释提醒。

---

## 提问概率：高

### 6. gRPC 和 HTTP REST 的区别？为什么项目里同时用？

**答**：项目中 HTTP REST 用于前端交互（登录/注册/历史消息），gRPC 用于内部服务通信（消息落库）。

**为什么不用 HTTP 落库**：
- **性能**：Protobuf 二进制序列化比 JSON 快 3-5 倍，消息体更小
- **强类型**：`.proto` 文件即服务契约，编译期类型检查，不会出现字段名拼写错误
- **HTTP/2**：多路复用，连接池复用，减少握手开销
- **模拟微服务**：虽在同一进程内，但架构上预留拆分的可能性（消息服务可独立部署）

**为什么不全部用 gRPC**：浏览器不支持直接调 gRPC，需要 gRPC-Web 或 gRPC-Gateway 转换，增加复杂度。

---

### 7. 消息落库为什么用异步 channel？不用 channel 行不行？

**答**：`internal/service/message_service.go` 中 `saveChan` 是容量 100 的缓冲 channel。

**用 channel 的目的**：不让消息持久化阻塞 WebSocket 的实时转发。用户的 `ReadPump` goroutine 在处理完路由转发后立即返回，落库交给后台 `saveWorker` 异步完成。如果同步写库，MySQL 的一次慢查询会让消息延迟飙升。

**为什么不用 goroutine 池**：`saveWorker` 单协程串行写库，保证消息写入顺序（这对聊天记录很重要）。channel 天然有 FIFO 特性和背压能力。

---

### 8. 群聊功能怎么实现的？房间广播怎么做？

**答**：`hub.go` 中 `rooms` 字段（`sync.Map`）管理房间：

- `JoinRoom`：`LoadOrStore` 获取房间成员表，Store 当前用户
- `BroadcastToRoom`：遍历成员表，跳过发送者，逐个 `SendToUser`
- `LeaveRoom`：从成员表删除用户

**与数据库的关系**：房间创建和成员关系通过 `RoomService` 持久化到 MySQL（`rooms` 表 + `room_members` 表），群聊消息落 `room_messages` 表。Hub 只管理在线状态，离线后自动从房间移除。

---

### 9. 敏感词过滤的 DFA 算法原理？

**答**：`internal/filter/dfa.go` 实现 DFA（Deterministic Finite Automaton，确定性有限自动机）。

**核心数据结构**：Trie 树（前缀树），每个节点是一个 `map[rune]*trieNode`。

**匹配过程**：
```
输入: "这是一个脏话测试"
1. 从"这"开始，查 Trie 根节点的 children 中是否有"这"→ 无，跳过
2. 从"是"开始 → 无，跳过
3. 从"脏"开始 → 有 → 继续查"话" → 有，且 isEnd=true → 命中
```

**时间复杂度**：O(n)，n 为文本长度，与敏感词数量无关。

**为什么不用正则**：正则需要把所有敏感词拼接成正则表达式，词库一大性能急剧下降。DFA 算法无论多少敏感词，每次只遍历文本一次。

---

### 10. 令牌桶限流的实现原理？

**答**：`internal/middleware/ratelimit.go`，使用 `golang.org/x/time/rate` 标准库。

**令牌桶原理**：
- 桶以固定速率（rps）生成令牌
- 每次请求消耗一个令牌，无令牌则拒绝（429）
- burst 允许瞬时突发（桶容量）

**三级限流设计**：
- **全局限流**（`GlobalRateLimit`）：100 QPS，保护整个服务
- **单 IP 限流**（`PerIPRateLimit`）：20 QPS/burst 40，防止单用户占满资源
- **接口限流**：登录 5 QPS / 注册 3 QPS，防暴力破解

**IP 限流的 IP 管理**：用 `sync.RWMutex` 保护 `map[string]*rate.Limiter`，每个 IP 独立一个限流器。IP 不会被清理（内存泄漏风险），但对于 IM 项目的用户规模来说可以接受。

---

## 提问概率：中

### 11. 优雅关闭（Graceful Shutdown）怎么做？为什么要依次释放？

**答**：`main.go` 后半段。

**流程**：
1. `signal.Notify` 注册 SIGINT/SIGTERM
2. 收到信号后：
   - `srv.Shutdown(ctx)` 关闭 HTTP（不处理新请求，等待现有请求处理完）
   - `hub.Shutdown()` 遍历所有 WebSocket 连接 Close
   - `gRPCServer.GracefulStop()` 等待 inflight RPC 完成
   - `config.CloseDB()` / `config.CloseRedis()` 释放连接池

**为什么要依次释放**：
- 先关 HTTP 防止新 WebSocket 连接进来
- 再关 WebSocket 给现有连接通知（前端收到 onclose）
- 最后关 DB/Redis 确保之前的写操作已 commit

---

### 12. Redis 在线状态怎么设计？为什么用两种数据结构？

**答**：`internal/service/online_service.go`。

- **Set（`online_users`）**：存储在线用户名列表，`SMembers` 获取全部在线用户
- **String（`user:{name}:online`）**：每个用户的独立 key，TTL 60 秒

**为什么要两种**：
- Set 用于 `/online` 命令展示在线用户列表，但 Set 无法给单个元素设 TTL
- String + TTL 实现心跳续期：每次收到 ping 刷新 TTL，60 秒无心跳自动过期
- 但只用 String 无法快速获取"所有在线用户"，所以 Set 做索引，String 做心跳

**改进点**：可以改用 Sorted Set，用时间戳做 score，定时扫过期成员，省掉 String key。

---

### 13. Docker Compose 的依赖等待和健康检查怎么配的？

**答**：`docker-compose.yml` 中：

- **MySQL healthcheck**：`mysqladmin ping` 每 5 秒检查一次，30 次重试（最多等 150 秒）
- **Redis healthcheck**：`redis-cli ping`
- **app depends_on**：`condition: service_healthy`，确保 MySQL 和 Redis 都就绪后才启动 App

**为什么不用 `wait-for-it.sh`**：`depends_on` + `healthcheck` 更原生，不需要额外脚本。生产环境可用 Docker 内置的 restart policy（`unless-stopped`）做自愈。

---

### 14. Viper 配置管理解决了什么问题？

**答**：`config/config.go` 使用 Viper 实现：

- **单一默认配置**：`config/config.yaml` 为所有配置提供默认值
- **环境变量覆盖**：Docker 部署时通过 `environment` 传入，如 `MYSQL_HOST=mysql`
- **类型安全**：`Config` 结构体 + `mapstructure` tag 编译期保证类型正确

**以前的问题**：`config/db.go` 和 `config/redis.go` 里散落着 `os.Getenv` 和硬编码默认值，改一个配置要翻多个文件。

---

### 15. 这个项目遇到的最大难点或踩过的坑？

**答**：（结合代码中的实际设计）

1. **离线消息推送的并发问题**：用户上线时拉取未读消息 → 逐条推送 → 标记已读，这个过程中有新消息到达怎么办？当前方案是在 `handleWebSocket` 中同步完成后再启动 `ReadPump`（先推离线、后接收在线消息），避免了并发问题但牺牲了实时性。

2. **gRPC 循环依赖**：`internal/logger` 初始化需要 `config.LogConfig`，但 `config` 包又在 `WaitForMySQL` 中引用了 `logger`。解决方案是让 `logger.Init(level, format string)` 接受基本类型参数而非结构体，断开循环依赖。

3. **sync.Map 的 Range 与 channel close 的竞态**：`hub.Shutdown()` 遍历关闭连接的同时，其他 goroutine 可能还在往已关闭连接的 Send channel 写数据。当前通过先 Close 连接（让 ReadPump/WritePump 自然退出）而非直接 close channel 来规避。

---

## 提问概率：中低

### 16. 如果日活 10 万，当前架构有哪些瓶颈？怎么改进？

**答**：

| 瓶颈 | 改进方案 |
|------|---------|
| 单机 WebSocket 连接数（Linux 约 6 万端口限制） | Nginx/LVS 做 4 层负载均衡，多实例部署 |
| Hub 内存单机 | 拆分为有状态服务，一致性哈希按 userID 路由 |
| Redis Pub/Sub 未使用 | 多实例间用 Redis Pub/Sub 或 Kafka 同步消息 |
| 单 MySQL 写压力 | 读写分离 + 消息表分库分表（按 from_id 哈希） |
| 消息可靠投递 | 引入 Redis Stream / RabbitMQ，ACK + 重试机制 |

---

### 17. Goroutine 泄漏怎么排查？项目里怎么避免的？

**答**：Go 中 goroutine 泄漏的常见原因：goroutine 在 channel 上阻塞且永远没有数据到来。

**项目中的防护措施**：
- `ReadPump` 和 `WritePump` 成对出现，Read 出错 → defer close(Send) → Write 的 range 自动退出
- `saveWorker` 随 `NewMessageService` 启动，生命周期和服务一致
- gRPC 调用使用 `context.WithTimeout(3s)`，防止网络异常时永久阻塞

**排查方法**：`runtime.NumGoroutine()` 监控，或 `pprof` 的 goroutine profile 查看阻塞栈。

---

### 18. Protobuf 和 JSON 的区别，为什么选 Protobuf？

**答**：
- **序列化效率**：Protobuf 二进制编码，体积约为 JSON 的 1/3，解析快 3-5 倍
- **Schema 即文档**：`.proto` 文件强制定义字段类型和编号，不兼容的变更编译期报错
- **向后兼容**：字段编号不变即可保障新老版本互操作
- **本项目场景**：内部 RPC 调用不需要人类可读，Protobuf 是最佳选择

前端仍用 JSON，因为浏览器原生支持，不需要额外的 protobuf.js。

---

### 19. 为什么用 bcrypt 而不是 SHA256/MD5 存密码？

**答**：
- bcrypt 自带 **salt**（盐值），每次加密生成随机盐，相同的密码产生不同的密文
- bcrypt 是 **慢哈希**，故意消耗 CPU（cost factor 10），暴力破解速度极慢
- SHA256 是快速哈希，GPU 可以每秒算数十亿次，彩虹表攻击风险高
- MD5 已被彻底攻破，不应用于密码存储

---

### 20. 你怎么用 AI（Claude Code）辅助开发的？效率提升在哪？

**答**：（简历中提到了 AI IDE）

- **架构设计**：描述需求 → AI 生成多种方案 → 选择并调整，比手动调研快 5 倍
- **代码生成**：模型/服务/中间件等模板化代码一次生成，40% 时间节省
- **重构**：全项目替换 log → zap 这类重复性工作，AI 自动完成 30+ 处修改
- **Debug**：编译错误直接贴给 AI 分析根因
- **文档**：README 和本面试题文档由 AI 辅助生成

但关键决策（如 sync.Map 选型、异步 channel 设计）仍需人工判断，AI 只是加速器。

---

> 建议：面试时结合代码具体行数回答，展示你真的写过代码而非背理论。例如 "你可以打开 `internal/ws/hub.go` 第 89 行，BroadcastToRoom 的实现是……"
