# 通知（notification，多通道）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`notification/`
> 契约：无独立配置（通道由通知类型决定）
> 取代：无｜被取代：无

## 1. 需求

一条通知按用户偏好投递到多通道（mail / sms / ws），复用 [mail.md](mail.md) / [sms.md](sms.md) / [websocket.md](websocket.md)，避免业务逐个调用。

## 2. 设计

```go
// notification/notification.go
type Notification interface {
    Channels() []string               // "mail" | "sms" | "ws"
    Mail() *mail.Message              // Channels 含 mail 时调用
    Sms() *sms.SendRequest
    Ws() (userID string, payload any)
}

type WSSender interface { // T86 最小 websocket 抽象;*websocket.Manager 实现
    SendToUser(userID string, data []byte)
}
type Notifier struct { /* 注入 mail.Mailer / sms.Sender / WSSender / queue.Queue */ }
func New(mailer mail.Mailer, smsSender sms.Sender, ws *websocket.Manager, q queue.Queue) *Notifier // 保留公开兼容
func NewWithWS(mailer mail.Mailer, smsSender sms.Sender, ws WSSender, q queue.Queue) *Notifier
func (n *Notifier) Rebind(mailer mail.Mailer, smsSender sms.Sender, ws *websocket.Manager, q queue.Queue)
func (n *Notifier) RebindWithWS(mailer mail.Mailer, smsSender sms.Sender, ws WSSender, q queue.Queue)
func (n *Notifier) Send(ctx context.Context, ntf Notification) error      // 遍历 Channels 分发
func (n *Notifier) SendAsync(ctx context.Context, ntf Notification) error // 走 queue 异步
```

- **单通道失败隔离**：某通道 error 记日志继续投递其余通道，最终返回聚合 error（不因邮件失败阻断短信）；短信返回 `*sms.PartialError`/`*sms.AllFailedError` 或任何 `SendResult.Fail>0` 都视为该通道失败，不会写入 dedup marker，也不记入 `axon:notified`，队列重试会重发该通道；只有通道完全成功才记录已送达。
- **异步投递**：默认同步；`SendAsync` 走 [queue.md](queue.md)（邮件/短信批量场景）。每条异步通知在消息体与 `Message.ID` 中带唯一 ID；已成功通道记录在 `msg.Headers["axon:notified"]`，同时写入注入的 cache（`axon:notification:delivered:<id>:<channel>`，默认 24h）。队列重试时只重发失败通道：Redis/database/memory/RabbitMQ 由头部记录保证；NSQ/RocketMQ 重投原始消息丢失更新后的头部时，由 cache 标记跳过已成功通道。`Notifier.SetDedupStore(cache, ttl)` 可调整 TTL 或关闭去重（传 nil）；Provider 中一旦显式调用（含传 nil），bootstrap 不再用 app.Cache 默认值覆盖。
- **并发去重 claim(T133)**：dedup cache 实现 `cache.AtomicLockStore`（内置 memory/redis/ristretto/database 均实现）时，`Handle` 在每个通道发送前用 `SetNX` 对 `(通知 ID, channel)` 原子 claim（value 为随机 owner token，TTL 同 dedup TTL）：claim 失败表示已送达或另一 goroutine 正在投递，直接跳过该通道；发送成功保留 claim 作为 delivered marker；发送失败用 owner 校验的 `CompareAndDelete` 释放 claim 以便队列重试。sender/Notification 方法 panic 时同样用 owner 校验的 `CompareAndDelete` 在有界 detached context 中释放 claim，再把 panic 原样向上传播（由队列消费层恢复/重试或调用方处理），不吞掉 panic。若释放失败，claim 保留到 TTL 过期，在该失败窗口内重试会跳过该通道并记录 warning。仅实现旧 `CacheInterface`（无 `SetNX`）的 store 降级为 read-then-write：发送前 `Fetch` 命中跳过、成功后 `Set`，并发时不保证原子（至少一次）。cache 不可用时 `SetNX`/读取失败记录 warning 并继续发送（best-effort，不丢通知；marker 写失败仅失去后续去重保护）。
- **复用**：不重写 mail/sms/ws，只做多通道编排与失败隔离。T86 起 websocket 依赖收敛为最小接口 `WSSender`；`New`/`Rebind` 保留 `*websocket.Manager` 兼容签名并适配，新代码/测试可用 `NewWithWS`/`RebindWithWS` 注入任意实现，nil sender 仅使 ws 通道返回 `not configured`，不影响其它通道。
- **部分失败语义**：短信多收件人部分失败时按“通道失败”处理(整个 sms 通道重试，已成功收件人可能重复收到，业务需接受 at-least-once 或拆单发送)；阿里云同步批量接口不能提供逐号码部分结果，见 [sms.md](../architecture/sms.md)。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-33 | 通知 | 多通道编排层，复用 mail/sms/ws，单通道失败隔离，异步走 queue |

## 4. 任务

- T38 notification：`Notifier` + `Notification` 接口 + 多通道分发（失败隔离）+ `SendAsync`。
- T86 Notification 资源清理：websocket 抽象为 `WSSender` 接口并按需注入，保持公开构造函数兼容。
