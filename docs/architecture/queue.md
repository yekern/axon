# 消息队列（Queue）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`queue/{queue.go,drivers.go,retry.go,compat.go,production.go,redis*.go,database*.go,sync.go,memory.go}`、`queue/contract/*`、`queue/internal/retry/*`、`queue/drivers/*`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

自建轻量 `Queue` 接口 + 官方 SDK 驱动，统一重试与死信语义。评估过通用 pub/sub 框架 `github.com/ThreeDotsLabs/watermill`——其对 RocketMQ/NSQ 无官方 pubsub（社区实现维护风险高），且重试/死信语义偏重，故自建接口更贴合本框架「统一接口 + 手动装配」的风格。

## 2. 设计

```go
// queue/queue.go
type Queue interface {
    Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error
    Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error
    Close() error
}

type Message struct {
    ID        string
    Body      []byte
    Headers   map[string]string
    Timestamp time.Time
    Attempts  int
}

// Handler 返回 nil 视为 ack；返回 error 视为 nack/requeue（at-least-once）
type Handler func(ctx context.Context, msg *Message) error
```

| driver | 后端 | SDK | 分组/主题语义 |
|---|---|---|---|
| `redis` | Redis Streams + 消费者组 | `github.com/redis/go-redis/v9`（复用） | topic=stream key，group=消费者组 |
| `rocketmq` | Apache RocketMQ（**实验性/未做真实 broker 验收**） | `github.com/apache/rocketmq-client-go/v2` | topic + tag，group=消费组 |
| `rabbitmq` | RabbitMQ (AMQP 0-9-1) | `github.com/rabbitmq/amqp091-go` | exchange + routing key + queue |
| `nsq` | NSQ（Go 编写，**实验性/未做真实 broker 验收**） | `github.com/nsqio/go-nsq` | topic + channel，group=channel |
| `database` | SQL 表（默认 `queue_jobs`） | 框架 `database` 连接（无新 SDK） | topic=行 `topic`；group 忽略（单逻辑消费组，多消费者竞争领取） |
| `sync` | 无（进程内同步执行） | 无 | topic 订阅者直接执行；仅开发/测试，生产被 `CheckProduction` 拒绝 |

要点：

- **统一重试 + 死信**：`retry.go` 封装消费循环——Handler 返回 error 则重试，达到 `retry_max`（`<=0` 视为首次失败即耗尽）投递到 `<topic>.dlq` 死信主题，避免毒消息无限 requeue。`Attempts` 对 NSQ/RocketMQ 使用 broker 投递计数，对 redis/database 使用序列化 `Message.Attempts` 框架自增（Redis 的 XAUTOCLAIM 只负责失联恢复，不代表重试次数）。Redis 消费者组从 `0` 起建组（消费前已发布的消息也会投递），消费者名 `<group>-<instanceUUID>-<worker>`；`XReadGroup` 返回的整批 entry 在调用任何 handler 前统一标记 inflight（`claimInflight` 原子去重），每 15s `XAUTOCLAIM` 回收超过 30s 未 ack 的 pending 消息，每个消费者每 10s 对本进程在途 entry 做 `XCLAIM ... JUSTID` 续期并原子跳过本进程在途 ID，避免慢 handler 批次中的后续消息被其它 consumer loop/实例重复处理；每次 `XADD`（普通/重试/DLQ/延迟迁移）带 `MAXLEN` 保留上限（`queue.redis.stream_max_len` 默认 10000，<=0 回退默认），防止 stream 无界增长；重试/死信只有在重新入队成功后才 XACK 原消息；非法 JSON/缺字段的毒消息转入 `<topic>.dlq` 而不中断消费。RabbitMQ/NSQ/RocketMQ 同样在死信/重试发布失败时保留/requeue 原消息，避免丢失。
- **panic 恢复**：消费循环外包 `recover`，Handler panic 转为 error 走重试/死信并记录堆栈（统一 zap 日志），不击穿消费 goroutine。
- **延迟消息**：`WithDelay(d)` 为可选能力——RocketMQ 原生延迟级别（超过 2h 返回 `ErrUnsupported`，不会静默截断）、RabbitMQ 用**固定 TTL 桶的队列级 `x-message-ttl` + DLX**（队列名 `topic.delay.<bucketMs>`，延迟向上取整到有限桶列表，不会早于请求时间且每 topic 队列数量有界；超过 int32 ms 上限报错；绑定到命名 exchange，空 exchange 走默认交换机按队列名路由）、Redis 用 ZSET（唯一 token 作成员，按到期时间排序）+ payload HASH，发布与到期迁移各由一段 Lua 脚本原子执行（`HSET+ZADD`；`XADD+HDEL+ZREM`），相同载荷不会合并，也不会在移除与入 stream 之间丢失、database 用 `available_at` 列；NSQ/sync 无原生延迟，返回 `ErrUnsupported` 由调用方降级。与 [storage.md](storage.md) 的 `UploadURL` 一致的可选能力约定。
- **RabbitMQ 可靠性**：连接关闭由 watcher 清空并惰性重连（发布失败/连接断开后的下一次发布或消费自动重新拨号）；拨号在不持有连接锁的情况下通过单飞 dial 状态执行，等待者共享同一次拨号结果；`Close` 先设置 closed 并关闭等待通道、取消并等待 consumer registry（有界），再关闭已有连接；拨号期间 `Close` 不被阻塞，延迟返回的连接发现 closed 后直接关闭且不安装为 active conn。消费 channel 关闭时 worker 中止当前轮并指数退避重建 consumer（未 ack 消息由 broker 重投）；发布使用 `publisher confirm + mandatory=true`，等待 confirm 并检测 basic.return/nack/timeout(10s)/context 取消，确认失败返回错误而不是静默丢消息；拓扑声明幂等可重建。
- **驱动差异收敛**：`PublishOption`（`WithTag`→RocketMQ tags、`WithRoutingKey`→RabbitMQ routing key、`WithDelay`）与 `ConsumeOption`（`WithConcurrency`）统一成函数式选项；不同驱动忽略或报错未知选项。
- **database 驱动**：`NewWithDeps`（bootstrap 调 `queue.NewWithDeps(cfg.Queue, queue.Deps{Redis: rc, DB: app.DB(), Env: cfg.App.Env})`）注入 GORM 连接；消息 JSON 存 `queue_jobs`（`topic`/`payload`/`available_at`/`locked_until`/`locked_by`）；单个 poller 按 `poll_interval` 轮询并通过信号量把 claim 到的行交给 `concurrency` 个 worker（空闲轮询与并发度无关，在途数量受并发度约束）；条件 UPDATE 抢占行（写入本次 lease token）+ 30s lease（续租与 ack/重试/死信都校验 `locked_by` 所有权）。lease 由 worker 启动续租 goroutine，每 `lease/3` 用独立的有界 context（`min(5s, lease/2)` 或测试/内部配置值）执行续租 UPDATE；续租 SQL 连续失败达到 `renewFailLimit`（默认 2 次）或 `RowsAffected==0`（被抢占/行被删）时标记 lost 并取消当前 handler context，worker 不把 lost 视为整个消费者失败；lost 任务跳过 finish，不 ack/requeue/覆盖其他 owner 的行，正常任务仍按 `Process` 结果 ack 删除 / 重试回写 / 死信写 `<topic>.dlq`；无法解码的毒行直接移入死信而不会卡死消费者；`table` 可配并做标识符校验；多消费者竞争领取（group 忽略）。
- **database lease fencing（T79）**：`queue_jobs` 增加 `locked_epoch` 单调 epoch；claim 条件 UPDATE 同时写入 owner token 并 `locked_epoch = locked_epoch + 1`，续租/ack/retry/死信条件同时匹配 `locked_by` + `locked_epoch`。运行期心跳复用 `lease.Heartbeat`（`renewFailLimit`/有界 context/失权取消 handler context）；失权后旧 owner 的 ack/retry/DLQ 写入返回 `errLeaseLost` 且不修改行、不写死信，新 owner epoch 严格递增杜绝回退。
- **database finish 边界（T147）**：Ack/Retry/DeadLetter 的 GORM 更新/事务使用有界 finish context（默认 2s）；调用方 ctx 已完成/取消时改用 `context.WithoutCancel(ctx)` + 超时保留请求上下文值并继续完成/超时收尾，不再退化为无超时 `context.Background()`。超时错误返回并记录日志，条件更新仍校验 `locked_by` + `locked_epoch`；未提交的行保持不变，等待 lease 过期后由后续消费者重新领取。
- **database 表创建**：`app.env != production`（本地/测试）驱动打开时自动 `EnsureDatabaseQueueTable` 建表，便于直接运行；`app.env=production` **不自动建表**，由 `go run . migrate` 在跑完文件迁移后调用 `queue.EnsureDatabaseQueueTable(app.DB(), cfg.Queue.Database.Table)` 幂等建表/补列（遵循 `queue.database.table`）；生产未迁移时 Publish/Consume 返回明确错误提示运行 `go run . migrate`；`migrate:rollback` 不回滚/删除队列表，避免误删队列数据。
- **sync 驱动（开发/测试）**：`Publish` 直接在调用方 goroutine 同步执行已通过 `Consume` 注册的 topic handler（handler panic 由 `Process` 恢复为 error），handler 错误直接返回给 `Publish`，不持久化、不重试、不写入死信；无订阅消费者时返回错误；`WithDelay` 返回 `ErrUnsupported`；`CheckProduction` 在 `app.env=production` 拒绝 `sync`。适合本地/测试不想启 worker/队列时。
- **NSQ / RocketMQ 实验性边界（T96 更新）**：本地真实 broker 集成回归已在 T90 通过，但跨机故障注入、网络分区、长期稳定性与生产级故障转移仍需业务独立验收。`CheckProduction` 在 production 要求 RocketMQ 有非空 `endpoint` 且 `access_key`/`secret_key` 必须成对配置（半配置明确报错）并校验 `queue.rocketmq.probe_mode`（`unverified|nameserver`），NSQ 要求非空且合法的 `host:port` nsqd 列表；bootstrap 在 production 使用 nsq/rocketmq 时记录更新后的 experimental 警告。RocketMQ SDK 无可靠 broker 健康检查：默认 `probe_mode=unverified` 明确返回 `ErrProbeUnverified` 使 `/readyz` fail-closed（不静默健康），显式 `probe_mode=nameserver` 仅做配置 endpoint 的 TCP 可达性 opt-in 探测并带诊断错误；NSQ `Probe` 覆盖全部配置 nsqd 的 producer 建连 + Nop 写入边界，不覆盖 consumer/lookupd/批量 ack/多 nsqd 跨机故障转移。文档与生成配置均标记为实验性，不声称真实 broker 往返通过。
- **消费者关闭生命周期（T127）**：Redis/Database/Memory/Sync 及可选外部驱动（RabbitMQ/NSQ/RocketMQ）在 `Consume` 启动时通过 `queue/internal/consumers.Registry` 注册可取消 consumer；`Queue.Close()` 拒绝新 `Consume`、取消全部活跃 consumer，并在有界等待（默认 1s）内等待 cooperative consumer 退出。调用方传入的 `ctx` 取消语义保持不变；阻塞 handler 不会让 `Close` 无限等待，超时返回明确错误。共享 go-redis/GORM 连接仍由 bootstrap 管理。
- **连接**：`redis` 驱动复用框架已有的 go-redis 连接；database 复用框架 GORM 默认连接；其余驱动各自建连接池。bootstrap 读 `queue.*` 按 `driver` 实例化并绑定 Application；可用 `bootstrap.Options.Queue` 构造期注入自定义队列（T93 后 Provider `SetQueue` 返回迁移错误）。
- **幂等**：`Message.ID` 支持业务侧去重（消费端按 ID 判重），框架不强制，避免与业务事务边界冲突。

## 3. 配置

```go
type QueueConfig struct {
    Driver      string `mapstructure:"driver"`       // redis|database|sync|rocketmq|rabbitmq|nsq
    Concurrency int    `mapstructure:"concurrency"`  // 消费并发
    RetryMax    int    `mapstructure:"retry_max"`    // 最大重试，超出进死信
    Redis       RedisQueueConfig    `mapstructure:"redis"`
    Database    QueueDatabaseConfig `mapstructure:"database"`
    RocketMQ    RocketMQConfig      `mapstructure:"rocketmq"`
    RabbitMQ    RabbitMQConfig      `mapstructure:"rabbitmq"`
    NSQ         NSQConfig           `mapstructure:"nsq"`
}

type QueueDatabaseConfig struct {
    Table        string        `mapstructure:"table"`         // 默认 queue_jobs
    PollInterval time.Duration `mapstructure:"poll_interval"` // 默认 100ms
}

type RedisQueueConfig struct {
    Stream       string `mapstructure:"stream"`         // 默认 stream key（topic 缺省时）
    Group        string `mapstructure:"group"`          // 默认消费者组
    StreamMaxLen int64  `mapstructure:"stream_max_len"` // 每 stream MAXLEN 上限（默认 10000，<=0 回退默认）
}
type RocketMQConfig struct {
    Endpoint      string `mapstructure:"endpoint"`
    AccessKey     string `mapstructure:"access_key"`
    SecretKey     string `mapstructure:"secret_key"`
    ProducerGroup string `mapstructure:"producer_group"`
    ConsumerGroup string `mapstructure:"consumer_group"`
}
type RabbitMQConfig struct {
    URL      string `mapstructure:"url"`
    Exchange string `mapstructure:"exchange"`
}
type NSQConfig struct {
    NSQD      []string `mapstructure:"nsqd"`
    Lookupd   []string `mapstructure:"lookupd"`
}
```

```toml
[queue]
driver = "redis"
concurrency = 10
retry_max = 3

[queue.redis]
stream = "events"
group = "app-consumer"
stream_max_len = 10000

[queue.database]
table = "queue_jobs"
poll_interval = "100ms"
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-9 | 消息队列 | 自建 `Queue` 接口 + 多驱动：Redis Streams / database / RocketMQ / RabbitMQ / NSQ + 开发/测试用 sync，统一重试与死信 |

## 5. 任务

- T13 消息队列：`Queue` 接口 + 统一重试/死信 + redis 驱动，验收 `go test ./queue -run 'TestRedis|TestRetryDLQ'`
- T14 队列云/独立驱动：rocketmq/rabbitmq/nsq 三驱动 + database（GORM 表轮询/ack/重试/死信/延迟/lease）+ sync（开发同步执行，生产拒绝），验收各自单测 mock/数据库/同步走接口
- T74 NSQ/RocketMQ 未验证边界：production 凭据配对/nsqd 校验、实验性警告、RocketMQ Probe 明确未验证错误与文档/模板边界
- T81 真实 Broker 集成测试套件：RabbitMQ/NSQ/RocketMQ 环境变量门控测试、本地 compose/脚本、NSQ 多 nsqd producer failover、Reconnect/DLQ/重试/批量/优雅关闭覆盖与诚实边界记录
- T90 真实外部依赖验收：RabbitMQ/NSQ/RocketMQ Docker Compose 实际执行与驱动修复（NSQ 手动 requeue/MaxInFlight、RocketMQ first-offset/早 rebalance/DLQ `_dlq`），S3 兼容存储真实往返验证；Probe fail-closed 与未覆盖范围继续记录
- T96 外部队列 Probe 收口：RocketMQ 默认 `probe_mode=unverified` fail-closed，显式 opt-in `nameserver` TCP 可达性探测并带诊断；NSQ Probe 覆盖全部配置 nsqd producer 建连/Nop 写入边界；production 警告与文档区分本地实连回归与跨机故障注入未验证
- T79 统一 Lease/Fencing 原语：database queue 增加 `locked_epoch` 写入/校验 fencing，心跳复用 `lease.Heartbeat`。
- T117 queue contract 与核心拆分：公共接口/Message/Options/Driver/Deps/Outcome 迁入 `queue/contract` 并通过 alias 保持 `queue.*` 兼容；`Process`/Publish/Consume 选项解析与消息 clone 迁入 `queue/internal/retry`；Redis delay/inflight 与 Database worker/lease 按职责拆文件；公开 Queue/Probe/Retry/DLQ/生产校验与 custom driver 注入不变。
- T118 可选驱动子包：RocketMQ/RabbitMQ/NSQ 实现迁入 `queue/drivers`（含驱动单测与真实 broker 集成测试），保留 `axon_core`/`axon_rocketmq`/`axon_rabbitmq`/`axon_nsq`/`axon_no_*` tags 与显式构造器；`rocketmq_probe` 策略常量/校验迁入 `queue/contract`，无实例打开由 `contract.ErrNoInstance` 映射 memory mock；驱动子包不反向 import public queue。
- T127 Consumer 关闭生命周期：新增 `queue/internal/consumers` registry；各核心/可选驱动 `Consume` 登记可取消 consumer，`Close()` 拒绝新消费、取消活跃 consumer 并在有界等待内收敛；外部 ctx 取消与阻塞 handler 边界保持不变。
