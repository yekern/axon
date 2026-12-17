# 异步 Worker 与生成项目消费者

> 状态:已确认|日期:2026-12-17
> 关联代码:`scaffold/templates/app/console/worker.go.tmpl`、`internal/jobs/registry.go`、`queue/`、`event/`、`notification/`
> 契约:[queue.md](../architecture/queue.md)、[event.md](../architecture/event.md)、[notification.md](../architecture/notification.md)、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

## 1. 为什么需要 worker

框架的异步能力最终都落到当前 `[queue]` 驱动:

| 生产方 | topic | 消费方 |
|---|---|---|
| `EventDispatcher.EmitQueue`(事件桥) | `<app.name>.events` | `EventDispatcher.Consume` |
| `Notifier.SendAsync`(异步通知) | `notifications` | `Notifier.Consume` |
| `Queue.Publish`(业务 job) | 业务自定义 topic | `Queue.Consume(ctx, topic, group, handler)` |

不启动消费者时,消息只会停留在 Redis Streams / database 表 / broker 中。

## 2. 生成项目的 worker 命令

`axon new` 生成 `app/console/worker.go`,并在 `app/providers.go` 的 `Commands` 中注册为 `worker`:

```bash
go run . worker
# 日志示例:
# worker started: jobs=[demo send_mail]
```

行为:

- 调用 `boot()` 启动完整 Application(配置/DB/Redis/cache/queue/notifier 等);
- 创建 `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`;
- 并发启动消费者:
  - `events`:`app.EventDispatcher().Consume(ctx, app.Name()+"-events", queue.WithConcurrency(conc))`
  - `notifications`:`app.Notifier().Consume(ctx, queue.WithConcurrency(conc))`
  - 每个注册 job:`app.Queue().Consume(ctx, topic, app.Name()+"-jobs", handler, ...)`;topic 来自 `internal/jobs.Snapshot()`
- 任一消费者返回非取消错误时取消其余消费者、等待全部退出、返回错误(进程非 0 退出);
- 收到 SIGINT/SIGTERM 或消费者出错后,命令返回,Cobra 外层 wrapper 自动执行 `shutdownBooted()`(close hooks + `logger.Sync()`)。

并发度来自 `[queue] concurrency`(默认 10);队列驱动/连接参数见 [queue.md](queue.md)。

## 3. 扩展 job

```bash
axon make job SendMail
```

生成 `internal/jobs/send_mail.go`:

```go
package jobs

func init() {
    Register("send_mail", NewSendMailJob().Handle)
}

type SendMailJob struct{}
func NewSendMailJob() *SendMailJob { return &SendMailJob{} }
func (j *SendMailJob) Handle(ctx context.Context, msg *queue.Message) error {
    // TODO: 处理 msg.Body / msg.Headers
    return nil
}
```

再运行 `go run . worker`,启动日志会包含 `send_mail`。也可以不使用注册表,在自定义 `app/console/*.go` 命令中直接 `app.Queue().Consume(...)`。

## 4. 运行要求

- 默认 `[queue] driver=redis`,需要 Redis 可用并配置在 `[redis]`;生产可用 `database`(需迁移队列表)或 broker 驱动。
- 多个 worker 实例会共享消费组:redis 使用 group `app.Name()+"-jobs"` / `app.Name()+"-events"` 做竞争消费;每个 worker 并发度是 `[queue] concurrency`。
- 若只需要部分消费者,可复制 `worker.go` 到自定义命令并删除不需要的 goroutine(或后续按业务拆分独立 worker 部署)。
- 消费必须是幂等的(at-least-once):重试/回收可能重复投递。

## 5. 验证

```bash
# 构建并在后台启动 worker(生成项目根目录;需 Redis 可达)
go build -o /tmp/axon-worker .
/tmp/axon-worker worker >/tmp/axon-worker.log 2>&1 &
pid=$!
# 等待启动完成(看到 worker started 日志)后再优雅停止
for i in $(seq 1 50); do
  grep -q 'worker started' /tmp/axon-worker.log && break
  sleep 0.1
done
kill -TERM "$pid"
wait "$pid"
echo "exit=$?"
grep 'worker started' /tmp/axon-worker.log
```
预期：退出码 `0`、无 panic；日志包含 `worker started: jobs=[demo send_mail]`（先执行 `axon make job SendMail` 时）。

生成项目已在 `routes:list`/`go build` 中校验 worker 模板编译;框架测试 `go test ./queue ./event ./notification ./scaffold` 覆盖各消费者基础行为。
