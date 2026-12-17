# WebSocket

> 状态:已确认|日期:2026-12-17
> 关联代码:`websocket/`、`router/router.go`(Upgrade)、`config/web.go`、`app_websocket.go`
> 契约:[websocket.md](../architecture/websocket.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[ws]
path = "/ws"               # 仅文档/默认路径;实际以 r.Upgrade(path) 为准
handshake_timeout = 10     # 秒
heartbeat = 30             # 秒;服务端 ping 间隔
bus_enabled = true         # Redis pub/sub 跨实例广播;单实例可关
allowed_origins = []       # 跨域 Origin 白名单;空=不限制(同源与无 Origin 始终放行),配置后只放行列表/`*`/同源
```

- `bus_enabled=true` 复用 `[redis]` 客户端做跨实例消息总线;单机/测试可设为 false。
- 多实例部署需共享 Redis 才能跨实例 `SendToUser/SendToRoom/Broadcast`。

## 2. 注册 WS 路由

```go
// 浏览器 WebSocket 不能在握手请求设置 Authorization;用 subprotocol 传 JWT:
// new WebSocket(url, ["Bearer", accessToken]) 或 protocol token 本身。
r.Upgrade("/ws", func(c *router.Context, conn *websocket.Connection) {
    // 握手已完成;鉴权链已运行(若路由链带 .Auth(),conn.Identity() 可用)
    id := conn.Identity()
    if id == nil {
        _ = conn.Send([]byte(`{"error":"unauthorized"}`))
        return
    }
    // conn.Send 入队到写泵(缓冲满返回 false);连接关闭前此回调应设置好房间等
    conn.Send([]byte(`{"type":"welcome","user":"` + id.UserID + `"}`))
}).Auth() // 可选:保护握手;浏览器子协议 Bearer token 会被 middleware.AuthRequired 解析
```

- `Router.Upgrade` 注册 GET 握手路由:握手失败直接返回;成功后调用 onConnect,再进入连接读/写泵直到连接关闭。
- `Connection` 方法:`Identity() *support.Identity`、`Send(data []byte) bool`、`OnMessage(func(*Connection, []byte))`、`Close()`。
- 客户端入站文本/二进制帧通过 `conn.OnMessage(...)` 处理(在 onConnect 中注册);回调运行在读泵 goroutine,长任务请自行开 goroutine;未注册时入站帧丢弃。handler panic 会被 recover 并写日志。

## 3. Manager 广播与房间

```go
m := app.WebSocket()

// 用户定向(本地按连接 Identity.UserID 匹配 + 总线跨实例)
m.SendToUser("u1", []byte(`{"type":"notify"}`))

// 广播 / 房间
m.Broadcast([]byte(`{"type":"announcement"}`))
// 在 onConnect 回调中(或持有 *Connection 时):
m.Join(conn, "room:1")
m.SendToRoom("room:1", []byte(`{"type":"msg"}`))
m.Leave(conn, "room:1")

// 连接数观测
n := m.ConnCount()
```

- `Join/Leave` 需在连接已注册且未关闭时调用;连接关闭会自动从 rooms/conns 移除。
- 通知的 `ws` 通道内部就是 `SendToUser`。

## 4. 示例与验证

- 生成项目:`app/routes/ws.go` 已注册受 `.Auth()` 保护的 `GET /ws`(`ws.connect`):握手成功后向连接发送 welcome JSON(浏览器传 `["Bearer", token]`)。`examples/captcha_ws.go` 提供 `WebSocketBroadcastDemo` / `WebSocketSendToUserDemo`。
- 本地获取 token:`TOKEN=$(go run . token:issue u1 2>/dev/null | sed -n 's/^access_token=//p')`,再连接 `ws://127.0.0.1:8080/ws` 并携带 `Sec-WebSocket-Protocol: Bearer, $TOKEN`。
- 框架测试:`go test ./websocket` 覆盖升级/鉴权子协议/房间/广播/用户定向/跨实例 bus/并发安全。

## 5. 注意

- 浏览器 `new WebSocket(url, ["Bearer", token])`:服务端会回选 `Bearer` 子协议;裸客户端可直接发 `Authorization: Bearer`。
- `Send` 是非阻塞入队,慢客户端缓冲满会返回 false(应用层可断开或丢弃);`heartbeat` 防止半开连接堆积。
- 生产环境通过 `allowed_origins` 限制跨域 Origin;不要信任 query token(URL 会进日志)。
