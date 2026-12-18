# 消息队列(queue)与 Job

> 状态:已确认|日期:2026-12-17
> 关联代码:`queue/`、`app_queue.go`、`internal/jobs` starter
> 契约:[queue.md](../architecture/queue.md)、[scaffold.md](../architecture/scaffold.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[queue]
driver = "redis"               # redis | database | sync | rocketmq | rabbitmq | nsq
concurrency = 10
retry_max = 3                  # 超过次数投递 <topic>.dlq

[queue.redis]
stream = "events"
group = "app-consumer"
stream_max_len = 10000         # 每 stream 的 MAXLEN 保留上限(<=0 使用默认 10000)

# [queue.database]
# table = "queue_jobs"
# poll_interval = "100ms"
# [queue.rocketmq]                # 实验性:本地真实 broker 回归已通过;生产级故障注入/长期稳定性需业务验收
# endpoint = "127.0.0.1:9876"    # production 必填;access_key/secret_key 必须成对配置
# access_key = ""
# secret_key = ""
# producer_group = ""
# consumer_group = ""
# probe_mode = "unverified"      # 默认 fail-closed;nameserver=显式 opt-in 仅探测 nameserver TCP 可达
# [queue.rabbitmq]
# url = "amqp://guest:guest@127.0.0.1:5672/"
# exchange = "app.exchange"
# [queue.nsq]                     # 实验性:未做真实 broker 验收;单 nsqd 故障转移未验证
# nsqd = ["127.0.0.1:4150"]       # production 必填且必须是合法 host:port
# lookupd = ["127.0.0.1:4161"]
```

- `sync`:进程内直接执行(仅开发/测试,生产启动校验拒绝)。
- `database`:需要先 `go run . migrate` 建队列表(或生产由迁移管理;启动校验禁止 production AutoMigrate)。
- `rocketmq`/`nsq` 当前仍标记为**实验性驱动**:本地真实 broker 集成回归已通过(T90),但批确认/跨机故障注入/长期稳定性仍需业务独立验收。production 下 bootstrap 会输出准确警告;`CheckProduction` 校验 RocketMQ `endpoint` 必填且 `access_key`/`secret_key` 必须成对配置(半配置直接启动失败),NSQ 要求非空且合法的 `nsqd` `host:port` 列表。RocketMQ `probe_mode` 默认 `unverified`(SDK 无可靠健康检查,`/readyz` 明确 503 fail-closed);可显式设置 `probe_mode = "nameserver"` opt-in 仅检查配置 endpoint 的 TCP 可达性(不代表 broker produce/consume/故障转移健康)。NSQ `Probe` 检查全部配置 nsqd 的 producer 建连 + Nop 写入边界,不覆盖 consumer/lookupd/批量 ack/跨机故障转移。
- 队列消费是独立长进程:生成项目用 `go run . worker` 启动内置消费者,详见 [worker.md](worker.md)。

## 2. 发布消息

```go
msg := &queue.Message{
    ID:      "order-1001",
    Body:    []byte(`{"order_id":1001}`),
    Headers: map[string]string{"source": "api"},
}
err := app.Queue().Publish(ctx, "orders", msg)

// 延迟投递(redis/database/rocketmq/rabbitmq 支持;NSQ/sync 返回 ErrUnsupported)
err = app.Queue().Publish(ctx, "orders", msg, queue.WithDelay(30*time.Second))
```

`Message` 字段:`ID`、`Body []byte`、`Headers map[string]string`、`Timestamp`、`Attempts`(框架维护重试计数);topic 通过 `Publish(ctx, topic, msg)` / `Consume(ctx, topic, group, handler)` 参数传入。

## 3. 消费消息(业务 worker)

```go
handler := func(ctx context.Context, msg *queue.Message) error {
    // 返回 nil = ack;返回 error = 重试,达到 retry_max 后进 <topic>.dlq
    return processOrder(ctx, msg.Body)
}
err := app.Queue().Consume(ctx, "orders", "orders-group", handler,
    queue.WithConcurrency(10),
)
```

- `Consume` 阻塞直到 `ctx` 取消;应在信号优雅退出上下文(生成项目 `worker` 命令已处理)。`Queue.Close()` 也会取消自身活跃 consumer 并在默认 1s 内等待 cooperative handler 退出；超时返回错误而不会无限阻塞；Close 后新 `Consume` 会被拒绝。
- 每次投递尝试次数:各驱动统一由 `queue.Process` 按 `retry_max` 控制并在耗尽后写 `<topic>.dlq`(`retry_max <= 0` 表示首次失败即死信,不会无限重试);redis 消息自带框架 `Attempts` 计数并用 XAUTOCLAIM 回收失联 pending(本进程处理中的整批 entry 在调用任何 handler 前统一标记 inflight,heartbeat 持续 XCLAIM 续期,reclaim 原子跳过本进程在途 ID,慢 handler 不会被同进程/其它实例重复执行),rabbitmq 用队列级 TTL 延迟桶 + DLX(不同延迟不互相阻塞),NSQ/RocketMQ 使用 broker 重投计数。
- 并发:`WithConcurrency(n)` 对 redis/database/memory/rabbitmq/nsq/rocketmq 均生效(NSQ 设置 MaxInFlight,RabbitMQ 设置 Qos 并起 n 个 worker,RocketMQ 设置消费 goroutine 数);database 驱动的 lease 续租每 `lease/3` 使用独立有界 context,连续失败达到阈值或 `RowsAffected==0` 时取消该 job 的 handler context 并跳过 finish,不会覆盖新 owner 的锁。database finish(Ack/Retry/死信) 使用有界 context(默认 2s;调用方 ctx 已取消/关闭时使用 detached 超时并保留上下文值),阻塞超时会返回错误并记录,不会无限拖住 worker/Close;超时的行保持不变,由 lease 过期后重新投递。
- Redis 延迟消息由 ZSET(唯一 token)+payload HASH 存储,发布与到期迁移用 Lua 脚本原子完成,不会因相同载荷合并或迁移中断丢失。
- RabbitMQ 发布启用 publisher confirm + mandatory 并检测 return/nack/timeout;连接断开后发布/消费自动重连并重建拓扑;延迟队列按固定 TTL 桶向上取整(每 topic 数量有界,不会早于请求延迟)。`Close` 不会等待未完成的网络拨号:先拒绝新消费并取消活跃 consumer(有界等待),再关闭已有连接;并发/延迟返回的拨号连接发现队列已关闭后会直接关闭,不会重新安装。
- 毒消息(非法 JSON/缺字段)会被隔离到 `<topic>.dlq`,不阻塞后续消息。
- 可选外部驱动(T118):RocketMQ/RabbitMQ/NSQ 实现位于 `queue/drivers` 子包,共享契约在 `queue/contract`;保留细粒度 build tags、生产 `CheckProduction`、RocketMQ `probe_mode` 与 NSQ 多 nsqd Probe;`queue.RocketMQDriver()` 等构造器及 `bootstrap.Options.QueueDrivers` 显式注入兼容,未配置实例时由 public `New` 保持 memory mock。

## 4. 生成项目的 Job 约定

生成项目把 job 注册在 `internal/jobs`:

```go
// internal/jobs/registry.go 提供 Register(topic, handler) / Snapshot() / Topics()
// internal/jobs/demo.go 注册了 demo topic
func init() {
    Register("send_mail", NewSendMailJob().Handle)
}

type SendMailJob struct{}
func NewSendMailJob() *SendMailJob { return &SendMailJob{} }
func (j *SendMailJob) Handle(ctx context.Context, msg *queue.Message) error {
    // TODO 处理 msg.Body / msg.Headers
    return nil
}
```

- 新增 job:`axon make job SendMail`(在生成项目根目录执行;生成 `internal/jobs/send_mail.go` 并 init 注册)。
- 启动 `go run . worker` 会自动消费 `internal/jobs.Snapshot()` 中的每个 topic(组名 `<app>-jobs`)。
- 业务也可以不用注册表,在自定义命令/Provider 里直接 `app.Queue().Consume(...)`。

## 5. 示例与验证

```bash
# 1) 先生成示例 job(可选): axon make job SendMail
#    启动 worker(需 Redis 可用,默认 queue.driver=redis)
go run . worker
# 输出:worker started: jobs=[demo]（生成 SendMail 后为 [demo send_mail]）

# 2) 在另一个终端发布一条 demo 消息(通过业务代码或 console 命令)
#    例如临时在路由/命令里调用 app.Queue().Publish(ctx, "demo", &queue.Message{Body: []byte("hi")})
```

- 生成项目:`internal/jobs/{registry,demo}.go`、`app/console/worker.go`、`examples/queue_event.go`。
- 框架测试:`go test ./queue` 覆盖 redis/database/sync/memory mock 的重试、死信、延迟、并发与毒消息,以及流程策略/边界;真实 broker/云 SDK 路径由 `TestBrokerIntegration*` 环境变量门控测试覆盖(无 broker 时自动 skip 并打印原因),生产前按所选 broker 执行 `scripts/broker-integration.sh` 或 `go test ./queue/drivers -run '^TestBrokerIntegration' -count=1 -v`(出现 `no tests to run` 视为门禁失败)。
- **真实 broker 集成测试(T81,默认 skip)**:
```bash
# 一键启动本地 compose(RabbitMQ + 2×nsqd + RocketMQ namesrv/broker)并运行:
scripts/broker-integration.sh
# 或指向已有 broker,无 broker 时测试逐项 SKIP 并说明原因:
scripts/broker-integration.sh --no-compose
AXON_TEST_RABBITMQ_URL=amqp://guest:guest@127.0.0.1:5672/ \
AXON_TEST_NSQ_NSQD=127.0.0.1:4150,127.0.0.1:4152 \
AXON_TEST_ROCKETMQ_ENDPOINT=127.0.0.1:9876 \
go test ./queue/drivers -run '^TestBrokerIntegration' -count=1 -v
```
- 覆盖范围:RabbitMQ 健康/优雅关闭、连接断开后重连、顺序投递与幂等、重试后 ack、DLQ;NSQ 健康/重连/优雅关闭、顺序与幂等、重试/DLQ、多 nsqd producer 故障转移(含不可达 nsqd 回退;要求至少 2 个 nsqd 地址执行多节点子用例);RocketMQ `probe_mode` 默认仍明确返回 `ErrProbeUnverified`、客户端关闭/重建、批量投递/幂等、重试后 ack、立即耗尽重试时 DLQ 与优雅关闭。未配置对应 `AXON_TEST_*` 时仅走 skip 路径,不会把 mock 或跳过结果写成真实 broker 往返。
- **T90 本地真实 broker 验证记录(2026-12-17)**:`scripts/broker-integration.sh` 在 Docker Compose RabbitMQ 3.13-management + 2×nsqd 1.3.0 + RocketMQ 5.3.2 上执行,修复并验证:
  - RabbitMQ 全部子用例(健康/优雅关闭、顺序幂等、断线重连、retry ack/DLQ)通过。
  - NSQ 驱动改为手动 `DisableAutoResponse` + `RequeueWithoutBackoff` 避免多 nsqd 连接下 go-nsq backoff 只恢复随机单连接导致重试卡住;consumer `MaxInFlight` 至少覆盖 nsqd 连接数并按 `WithConcurrency` 开 handler;重试/DLQ/多 nsqd 故障转移通过。
  - RocketMQ 驱动设置新 group `ConsumeFromFirstOffset`、启动后有限次早触发 `Rebalance` 并补充真实 DLQ topic 命名 `topic+"_dlq"`(RocketMQ topic 不允许 `.`);真实 broker 上客户端重建、批量/headers/幂等、retry ack、立即耗尽重试 DLQ、优雅关闭均通过(Probe 仍 fail-closed 返回 `ErrProbeUnverified`)。
  - 该记录只代表本地真实 broker 回归;生产故障注入/跨机网络分区/长期稳定性仍需业务独立验收,production 的 NSQ/RocketMQ 实验性告警保留并更新为“本地实连已回归、跨机故障注入/长期稳定性需独立验收”。

## 6. 注意

- `queue.driver=redis` 的 stream 会持久化在 Redis 中;`stream_max_len` 通过 XADD `MAXLEN` 对普通/重试/死信/延迟迁移统一限长(默认 10000,<=0 回退默认值),避免长期运行无限增长;不同环境建议配置不同 stream 前缀/Redis db。
- 消费 handler 必须幂等(at-least-once 语义,异常/超时可能重复投递)。
- DLQ topic 需要另外的消费者/巡检处理,不会自动重试。
