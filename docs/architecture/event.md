# 事件系统（Event）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`event/`
> 契约：[framework-overview.md](framework-overview.md)
> 取代：无｜被取代：无

## 1. 需求

**自研轻量进程内调度器，不用裸 goroutine，也不上重框架。** 裸 goroutine 的问题：高流量下 goroutine 泛滥、handler panic 直接击穿、无统一错误/日志处理、无法串中间件；三方 `asaskevich/EventBus`/`gookit/event` 偏简单、无 context/类型化；`watermill` 已在 [queue.md](queue.md) 评估（偏消息路由、重）。故自研，并留「事件 → 消息队列」桥接，本地事件可无损升级为跨服务/可重放事件。

## 2. 设计

```go
// event/event.go
type Event interface { Name() string }
type Handler func(ctx context.Context, e Event) error

// event/dispatcher.go
type Dispatcher struct {
    handlers map[string][]Handler
    pool     *WorkerPool       // 有界 worker，异步不裸开 goroutine
    mw       []Middleware
}
func NewDispatcher(opts ...Option) *Dispatcher
func (d *Dispatcher) On(name string, h Handler)                // 注册
func (d *Dispatcher) Emit(ctx context.Context, e Event) error  // 同步：顺序执行，返回首个 error
func (d *Dispatcher) EmitAsync(ctx context.Context, e Event)   // 异步：投 worker pool，失败记日志；剥离取消但保留 context value
```

- **panic 恢复**：每个 handler 外包 recovery 中间件，panic 记入统一日志，不击穿进程；worker pool 对任意异步 job 的 panic 也做兜底 recover；`Emit(nil)` 返回错误而不是 panic。
- **错误语义**：`Emit` 顺序执行并在首个 error 返回；`EmitAsync` 无返回值，错误经 `onError` 记录（`WithErrorHandler(nil)` 安全忽略）；`EmitAsync` 对调用方 ctx 做 `context.WithoutCancel`，避免 HTTP 请求结束后任务拿到已取消上下文。
- **覆盖重绑**：队列在构造期通过 `bootstrap.Options.Queue`/配置装配，bootstrap 会把默认 dispatcher 的队列桥接到最终 queue；Provider 阶段 `app.SetQueue` 已被 T93 拒绝（需改用 Options）。`Dispatcher.SetQueue` 可在启动期手动替换。
- **有界并发(T86/T135)**：异步走 worker pool（`pool size` 可配，默认上限 100），替代裸 `go func()`。Worker 在 `Submit` 时按需启动（最多 pool size 个），空闲 250ms 自动退出；空闲 Dispatcher 不常驻 100 个 goroutine，`Submit` 维持有界 backpressure，重入提交不会自锁。`Close()` 停止接收新任务并通知 worker 排空已提交缓冲，外部等待最多 `poolCloseTimeout`(2s)：协作式 handler 全部完成后才返回；若 handler 阻塞，超时后记录 warning（`unfinished`/`queued`/`workers`/`timeout` 字段）并在安全边界返回，仍在运行的 worker 在 handler 返回后继续排空剩余任务并退出；超时不提前丢弃已接受任务。`Close()` 幂等，Close 后 `Submit`/`EmitAsync` 返回 false/走 `onError`，不再执行新任务；handler 应避免无限阻塞以匹配有界关闭预期。
- **队列桥接**：`EmitQueue(ctx, e)` 把事件序列化后 `queue.Publish` 到约定 topic，消费端 `Consume` 回来再 `Emit`——复用 [queue.md](queue.md) 的重试/死信。
- **序列化契约(T86)**：事件注册表 `Register(name string, ctor func() Event)` 建立「事件名 ↔ 类型」映射；`EmitQueue` 编码为 JSON envelope(`type` + `payload` + `id` + `timestamp` + 可选 `headers`)，并将同一 UUID 写入 `queue.Message.ID`；消费端按 `type` 反序列化还原具体 `Event` 再 `Emit`。`Consume` 将队列投递元数据注入 handler context:通过 `event.DeliveryFromContext(ctx)`（别名 `MessageMetaFromContext`）读取 `ID`、`EnvelopeID`、`Timestamp`、`Headers`、`Attempts`；`Message.ID` 缺失时回退 envelope ID，队列 headers 与 envelope headers 合并保留（优先保留 broker 更新后的 headers）。未知 `type` 记日志并进死信，不丢不崩。
- **幂等**：topic 约定 `<app>.events`；每次 `EmitQueue` 生成唯一 UUID 作为 `queue.Message.ID`（同一事件重复发生不会误判重复；broker 重投保留原 ID），at-least-once 重试下由消费端按 ID 去重（业务自行判重，框架不强制）；nil 事件直接返回错误/走错误回调而不 panic。
- **解耦装配**：Provider func 里 `On(...)` 注册 handler，业务不直接持有 Dispatcher。

## 3. 配置

无独立配置段（worker pool 大小等作为 `NewDispatcher` 选项）。

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-10 | 事件系统 | 自研进程内 `Dispatcher`（有界 worker pool + panic 恢复 + 队列桥接），不用裸 goroutine/重框架 |

## 5. 任务

- T15 事件系统：Event/Dispatcher + worker pool + panic 恢复 + 队列桥接，验收 `go test ./event -run 'TestEmit|TestEmitAsync|TestPanicRecover'`
- T86 Event 资源清理：WorkerPool 懒启动/idle 退出/Close 无泄漏；队列 envelope 保留 Message.ID/时间戳/headers 并通过 DeliveryFromContext 透传。
