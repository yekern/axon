# WebSocket

> 状态：已确认｜日期：2026-12-16
> 关联代码：`websocket/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

长连接管理（hub）+ 鉴权升级入口，与 HTTP 鉴权身份对齐。

## 2. 设计

选型 `github.com/gorilla/websocket`。

`websocket.Manager`（hub）：`Register/Unregister` 连接、`Broadcast`、按房间 `SendToRoom`；每连接双 goroutine 读写泵 + 心跳 ping/pong。会话状态（房间、用户）由 `Manager` 维护，与 HTTP 鉴权身份对齐。

- **多实例广播**：`Manager` 是进程内 hub；多实例部署时用 Redis pub/sub 作消息总线——频道默认由 `websocket.DefaultBusChannel(cfg.App.Name, cfg.App.Env)` 派生（`axon:ws:bus:<app.name>:<app.env>`），也可用 `[ws] bus_channel` 显式覆盖，避免共享 Redis 的不同 Application 互相收到广播。`Broadcast`/`SendToRoom`/`SendToUser` 本地投递后以默认 2s 有界 context 发布到总线，Publish 超时/失败记录日志且不阻塞本地投递。`Manager.CloseWithTimeout` 并行关闭连接与 bus，整体受同一 deadline 约束，避免慢 bus 造成串行关闭长尾。`redisBus.Publish` 无 deadline 时自动追加 2s 超时；`redisBus.Close()` 有界等待接收 goroutine 退出。单实例可关闭该适配器。`SendToRoom("")`/`Join(c, "")` 会被忽略（空 `Room` 是广播哨兵，避免误发全员）。
- **Origin 策略**：默认 `allowed_origins=[]` 只允许无 `Origin` 的非浏览器客户端和同源（Origin host == 请求 Host）；跨域浏览器握手默认拒绝，必须显式配置 `allowed_origins`（精确 `scheme://host[:port]`，`"*"` 为显式放开全部，不建议生产使用）。恶意/未列入的 Origin 在 gorilla Upgrade 阶段返回 403。
- **连接生命周期**：`Identity.ExpiresAt` 从 access token 的 `exp` 解析；`Connection` 在 token 到期时由 expiry watcher 关闭，read deadline 同时被 `ExpiresAt` 截断，过期连接拒绝 `Send`、不能继续收写。`Manager.SetIdentityValidator(fn)` 可在 upgrade/心跳/发送/入站检查时执行外部撤销或 denylist 校验；`Manager.DisconnectUser(userID)` 可立即断开指定用户的所有在线连接。过期的 identity 在 upgrade 阶段直接返回 401。
- **入站消息**：`Connection.OnMessage(func(*Connection, []byte))` 注册文本/二进制帧回调（在 `onConnect` 内、`Run` 前调用；nil 清除）。回调运行在读泵 goroutine，阻塞会停止读取与 pong 处理，长任务应自行派发；handler panic 会被 recover 并记录日志。未注册回调时入站帧按原行为丢弃。
- **定向投递边界**：`SendToUser(userID, data)` 按 `Identity.UserID` 匹配所有连接；多租户/多 guard 若存在同名 userID，需使用全局唯一 ID 或在业务侧封装带租户的定向发送。
- **升级鉴权**：JWT **不放 query**（会被 `AccessLog`/代理记录）；握手时放 `Sec-WebSocket-Protocol` 子协议或 `Authorization` 头（或一次性 ticket），升级前走同一套 `Auth` 中间件校验权限码。浏览器子协议支持 `["Bearer", "<jwt>"]`（服务端回显 `Bearer`）或单个 JWT 形状的协议 token；原始客户端仍可用 `Authorization: Bearer <jwt>` 或 `Sec-WebSocket-Protocol: Bearer <jwt>`。`onConnect` panic 会关闭并注销已升级连接，不泄漏。
- **路由内省**：`Router.Upgrade(path, ...)` 纳入 `Route` 元数据与 `Routes()`，`routes:list` 可列出 WS 路由与权限；升级后连接随优雅关闭（[core-architecture.md](core-architecture.md) §3）统一断开。`Manager.Close()`/`CloseWithTimeout()` 会关闭全部连接、等待读写泵（及升级 handler 退出由 `Router.WaitActive` 协同）并在有界超时后关闭 bus。
- **安全约束**：浏览器 token 放 `Sec-WebSocket-Protocol`，不放 query；access token 本身无服务端黑名单，连接寿命以 `exp` 为上限，需要更短寿命时调短 `jwt` TTL 或提供 `IdentityValidator`/业务调用 `DisconnectUser`。

## 3. 配置

```go
type WSConfig struct {
    Path             string   `mapstructure:"path"`              // 升级路径
    HandshakeTimeout int      `mapstructure:"handshake_timeout"` // 握手超时（秒）
    Heartbeat        int      `mapstructure:"heartbeat"`         // 心跳间隔（秒）
    BusEnabled       bool     `mapstructure:"bus_enabled"`       // Redis pub/sub 跨实例广播；单实例可关
    BusChannel       string   `mapstructure:"bus_channel"`       // 可选 Redis pub/sub 频道；空=DefaultBusChannel(app.name, app.env)
    AllowedOrigins   []string `mapstructure:"allowed_origins"`   // 跨域 Origin 白名单；空=仅同源与无 Origin（跨域拒绝），"*"=显式放开全部
}
```

```toml
[ws]
path = "/ws"
handshake_timeout = 10
heartbeat = 30
bus_enabled = true
# bus_channel = ""    # 可选；默认 axon:ws:bus:<app.name>:<app.env>
allowed_origins = []   # 默认只允许同源/无 Origin；跨域需显式列出
```

- **Redis bus 可靠性(T124)**:`NewRedisBus` 订阅在连接失败时返回错误并记录 degraded 日志,后台按退避重试重新订阅;pub/sub channel 关闭或连接错误后自动重建订阅,避免多实例广播静默停止;`Close` 取消重连/接收并有界等待,保持 `Bus` 公开接口和消息协议不变。
## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-4 | WebSocket 库 | gorilla/websocket |

## 5. 任务

- T7 WebSocket Manager + 升级入口
- T124 Redis bus 订阅失败与断线重连可靠性:初始订阅错误上报、退避重连、channel 关闭恢复、Close 停止重连并有界返回。
