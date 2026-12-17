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

- **多实例广播**：`Manager` 是进程内 hub；多实例部署时用 Redis pub/sub 作消息总线——本实例 `Broadcast`/`SendToRoom` 时同时 `PUBLISH` 到 `ws:bus` 频道，各实例订阅后只对本进程连接投递。单实例可关闭该适配器。
- **升级鉴权**：JWT **不放 query**（会被 `AccessLog`/代理记录）；握手时放 `Sec-WebSocket-Protocol` 子协议或 `Authorization` 头（或一次性 ticket），升级前走同一套 `Auth` 中间件校验权限码。浏览器子协议支持 `["Bearer", "<jwt>"]`（服务端回显 `Bearer`）或单个 JWT 形状的协议 token；原始客户端仍可用 `Authorization: Bearer <jwt>` 或 `Sec-WebSocket-Protocol: Bearer <jwt>`。`onConnect` panic 会关闭并注销已升级连接，不泄漏。
- **路由内省**：`Router.Upgrade(path, ...)` 纳入 `Route` 元数据与 `Routes()`，`routes:list` 可列出 WS 路由与权限；升级后连接随优雅关闭（[core-architecture.md](core-architecture.md) §3）统一断开。

## 3. 配置

```go
type WSConfig struct {
    Path             string `mapstructure:"path"`              // 升级路径
    HandshakeTimeout int    `mapstructure:"handshake_timeout"` // 握手超时（秒）
    Heartbeat        int    `mapstructure:"heartbeat"`         // 心跳间隔（秒）
    BusEnabled       bool   `mapstructure:"bus_enabled"`       // Redis pub/sub 跨实例广播；单实例可关
}
```

```toml
[ws]
path = "/ws"
handshake_timeout = 10
heartbeat = 30
bus_enabled = true
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-4 | WebSocket 库 | gorilla/websocket |

## 5. 任务

- T7 WebSocket Manager + 升级入口
