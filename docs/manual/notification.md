# 多通道通知(notification)

> 状态:已确认|日期:2026-12-17
> 关联代码:`notification/`、`app_notification.go`、`internal/notifications`、`websocket/`
> 契约:[notification.md](../architecture/notification.md)
> 取代:无|被取代:无

## 1. 配置

通知本身无独立配置段,复用:

- `[mail]`(mail 通道)、`[sms]`(sms 通道)、`[websocket]` / `[ws]` + `[redis]`(ws 通道)
- `[queue]`(异步通知 `SendAsync`/`Consume`)

本地开发默认 `mail.driver=log`、`sms.driver=log`,会把内容写入统一日志;production 启动校验拒绝 `log` 驱动(需配置真实驱动)。

## 2. 定义通知

实现 `notification.Notification` 接口:

```go
type Notification interface {
    Channels() []string // 支持 "mail" | "sms" | "ws",大小写/空白归一化,去重
    Mail() *mail.Message
    Sms() *sms.SendRequest
    Ws() (userID string, payload any)
}
```

只把 `Channels()` 中声明的通道的 payload 填好(框架只调用对应 accessor):

```go
type Welcome struct {
    To      string
    MailMsg *mail.Message
}
func (n *Welcome) Channels() []string   { return []string{"mail"} }
func (n *Welcome) Mail() *mail.Message  { return n.MailMsg }
func (n *Welcome) Sms() *sms.SendRequest { return nil }
func (n *Welcome) Ws() (string, any)    { return "", nil }
```

生成项目已带 `internal/notifications/welcome.go`;新增用 `axon make notification OrderPaid` 生成到 `internal/notifications/`。

## 3. 发送

```go
n := notifications.NewWelcome()
n.MailMsg = &mail.Message{
    To:      []string{"user@example.com"},
    Subject: "Welcome",
    Text:    "Hello from Axon",
}

// 同步:按通道顺序投递,单通道失败记日志并继续其它通道,最终 errors.Join 聚合返回
if err := app.Notifier().Send(ctx, n); err != nil {
    // 可能部分通道已成功
}

// 异步:序列化为队列消息发到 notifications topic,由 worker 消费
if err := app.Notifier().SendAsync(ctx, n); err != nil {
    // 仅发布失败;真正投递在 worker
}
```

- 异步消息由 `app.Notifier().Consume(ctx, opts...)` 消费;生成项目 `worker` 已包含该消费者(见 [worker.md](worker.md))。
- 异步重试会跳过已成功的通道(消息头 `axon:notified` + cache 按通知 ID/通道记录,默认 24h),避免单通道失败导致成功通道重复投递;驱动头部持久化差异见 architecture/notification.md。`Notifier.SetDedupStore(cache, ttl)` 可调整去重缓存/TTL(传 nil 关闭);Provider 中一旦显式调用,启动后 bootstrap 不会再用 `app.Cache()` 默认值覆盖它。
- 并发/重复投递去重:dedup cache 支持 `cache.AtomicLockStore` 时,`Handle` 发送前按 `(通知 ID, channel)` 原子 claim(`SetNX`),并发 Handle 同一通知时外部 sender 至多发送一次;发送失败或 sender/Notification 方法 panic 时会释放 claim 以便重试(panic 清理使用 detached bounded context,并继续向上传播原 panic;释放失败时 claim 保留到 TTL,期间该通道跳过);仅旧 `CacheInterface` 时降级为发送前读取 + 成功后写入标记,不保证并发原子。cache 不可用/标记读写失败会记录 warning 并继续发送(best-effort,不丢通知)。注意 claim TTL 与去重 TTL 相同,进程在 claim 后崩溃的窗口按已接受边界处理。
- `ws` 通道通过 `websocket.Manager.SendToUser(userID, data)` 发送 JSON payload。

## 4. 示例与验证

- 生成项目:`internal/notifications/welcome.go`、`examples/notification.go`(`NotifyDemo`)。
- 运行 `NotifyDemo`(或 `go run . worker` 消费 `SendAsync`):本地 mail log 驱动会在日志中打印 `mail: log sender {"to":[...],"subject":"Welcome",...}`。
- 失败隔离:`Send` 同时配 mail+sms 时,若 sms 报错,mail 仍发出且返回聚合错误。

## 5. 常见问题

- **通道未配置**:`Notifier` 对应的 mailer/sms/ws 为 nil 时该通道返回 `not configured` 错误;其它通道继续。
- **payload is nil**:声明了某通道但未填空 payload(如 `Channels` 含 `mail` 但 `MailMsg=nil`)会报错。
- **生产 env 启动失败**:把 `[mail]`/`[sms]` 从 `log` 切换到真实驱动并配置凭据;本地测试保持 `local/dev`。
