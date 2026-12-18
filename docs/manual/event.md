# 事件(event)与监听器(listener)

> 状态:已确认|日期:2026-12-17
> 关联代码:`event/`、`app_event.go`、`internal/events`、`internal/listeners`
> 契约:[event.md](../architecture/event.md)
> 取代:无|被取代:无

## 1. 配置与后端

事件系统无独立配置段;异步/跨实例事件桥复用 `[queue]`(bootstrap 在 queue 就绪后创建 `event.Dispatcher` 并配置 `WithQueue`,topic 为 `<app.name>.events`)和当前 cache/queue 后端。

- `app.EventDispatcher()` 返回 `*event.Dispatcher`。
- 事件需要实现 `event.Event` 接口:

```go
type Event interface {
    Name() string
}
```

生成项目事件示例:

```go
// internal/events/user_registered.go
type UserRegistered struct {
    UserID string `json:"user_id"`
}

func (*UserRegistered) Name() string { return "user_registered" }
func init() {
    Register("user_registered", func() event.Event { return &UserRegistered{} })
}
```

`Register` 把构造器登记到 `internal/events` 注册表,供队列桥接反序列化。

## 2. 发出事件

```go
d := app.EventDispatcher()

// 同步:按注册顺序内联执行监听器,遇到首个错误即返回
err := d.Emit(ctx, &events.UserRegistered{UserID: "u1"})

// 异步:在 dispatcher 的 worker pool 执行监听器(不阻塞当前请求,无返回值)
d.EmitAsync(ctx, &events.UserRegistered{UserID: "u1"})

// 队列桥:发布到 <app>.events,由 worker 进程消费
_ = d.EmitQueue(ctx, &events.UserRegistered{UserID: "u1"})
```

## 3. 注册监听器

```go
// 方式一:直接注册(Provider 中)
d.On("user_registered", func(ctx context.Context, e event.Event) error {
    evt, ok := e.(*events.UserRegistered)
    if !ok { return fmt.Errorf("unexpected event %T", e) }
    return sendWelcome(ctx, evt.UserID)
})

// 方式二:生成项目 local registry(推荐,自动接线)
// internal/listeners/user_registered.go
func init() {
    Handle("user_registered", HandleUserRegistered)
}
func HandleUserRegistered(ctx context.Context, e event.Event) error {
    // 业务处理;Emit 返回首个 error,EmitAsync 记录到 onError
    return nil
}
```

`app/providers.go` 的 `events` Provider 会执行 `appevents.Bind(d)` + `applisteners.Bind(d)`,所以放 `internal/events`/`internal/listeners` 的文件自动生效。新增文件用:

```bash
axon make event OrderPaid --fields "order_id:string amount:int"
axon make listener OrderPaid
```

## 4. 结构体与选项

- `event.NewDispatcher(opts...)`:bootstrap 已创建;可选项 `WithPoolSize(n)`(EmitAsync 默认 100)、`WithMiddleware(...)`、`WithQueue(q, topic)`、`WithErrorHandler(fn)`。
- `Dispatcher` 导出方法:`On(name, handler)`、`Register(name, ctor)`、`Emit(ctx, e)`、`EmitAsync(ctx, e)`、`EmitQueue(ctx, e)`、`Consume(ctx, group, opts...)`、`Close()`。
- Handler panic 会被 recover 转成 error 并通过统一 logger 记录堆栈,不会击穿调用方。
- `Dispatcher.Close()` 有界:停止接收新异步任务并等待 worker 排空已提交任务,最多等待内部 2s;若 handler 阻塞超时会记录 warning(`unfinished`/`queued`/`workers`/`timeout`)并在边界返回,后台 worker 在该 handler 返回后继续排空队列再退出。`Close` 后 `EmitAsync` 被拒绝并上报 onError;监听器应尽快返回/避免无限阻塞(异步 context 已剥离调用方取消,需自行设置超时)。

## 5. 示例与验证

- 生成项目:`internal/events/user_registered.go`、`internal/listeners/user_registered.go`、`examples/queue_event.go`(`EventDemo`/`EventQueueDemo`)。
- 手动验证同步事件:
  ```go
  app.EventDispatcher().Emit(ctx, &events.UserRegistered{UserID: "u1"})
  ```
  会触发监听器日志 `event received: user_registered`。
- 队列桥验证:`EmitQueue` 发布后启动 `go run . worker`(消费 `<app>-events`),监听器在 worker 中执行。

## 6. 注意

- `EmitQueue` 依赖队列驱动不是 `sync`,且需要 worker 进程运行;否则事件会停留在队列中。
- 队列桥反序列化依赖 `internal/events` 的构造器注册;手工新增事件类型务必在 `init` 中调用 `Register`。
-- `EmitAsync` 的 worker pool 有界,队列满时短暂等待后可能丢弃并上报 onError;调用方 ctx 的取消会被剥离(保留 trace 等 value),避免请求结束后异步任务拿到已取消上下文;强可靠场景用 `EmitQueue`。`Dispatcher.Close()` 有 2s 有界等待超时语义,不要在监听器内无限阻塞;关闭后不再接收异步任务。
