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

type Notifier struct { /* 注入 mail.Mailer / sms.Sender / ws.Manager */ }
func (n *Notifier) Send(ctx context.Context, ntf Notification) error      // 遍历 Channels 分发
func (n *Notifier) SendAsync(ctx context.Context, ntf Notification) error // 走 queue 异步
```

- **单通道失败隔离**：某通道 error 记日志继续投递其余通道，最终返回聚合 error（不因邮件失败阻断短信）。
- **异步投递**：默认同步；`SendAsync` 走 [queue.md](queue.md)（邮件/短信批量场景）。队列重试时已成功通道记录在 `msg.Headers["axon:notified"]`，驱动持久化该头时只重发失败通道（Redis/database/memory/RabbitMQ；NSQ/RocketMQ 重投原始消息仍可能整条重发）。
- **复用**：不重写 mail/sms/ws，只做多通道编排与失败隔离。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-33 | 通知 | 多通道编排层，复用 mail/sms/ws，单通道失败隔离，异步走 queue |

## 4. 任务

- T38 notification：`Notifier` + `Notification` 接口 + 多通道分发（失败隔离）+ `SendAsync`。
