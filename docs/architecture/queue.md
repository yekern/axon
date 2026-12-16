# 消息队列（Queue）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`queue/`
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
| `rocketmq` | Apache RocketMQ | `github.com/apache/rocketmq-client-go/v2` | topic + tag，group=消费组 |
| `rabbitmq` | RabbitMQ (AMQP 0-9-1) | `github.com/rabbitmq/amqp091-go` | exchange + routing key + queue |
| `nsq` | NSQ（Go 编写） | `github.com/nsqio/go-nsq` | topic + channel，group=channel |

要点：

- **统一重试 + 死信**：`retry.go` 封装消费循环——Handler 返回 error 则重试，超过 `retry_max` 投递到 `<topic>.dlq` 死信主题，避免毒消息无限 requeue。`Attempts` 由各驱动自带的投递计数（NSQ/RocketMQ）或 redis stream 的 `xclaim` 重试次数填充，驱动缺失时框架自增。
- **panic 恢复**：消费循环外包 `recover`，Handler panic 转为 error 走重试/死信并记录堆栈，不击穿消费 goroutine。
- **延迟消息**：`WithDelay(d)` 为可选能力——RocketMQ 原生延迟级别、RabbitMQ 用 TTL+DLX、Redis 用 sorted set 延迟队列；NSQ 无原生延迟，返回 `ErrUnsupported` 由调用方降级。与 [storage.md](storage.md) 的 `UploadURL` 一致的可选能力约定。
- **驱动差异收敛**：`PublishOption`（`WithTag`→RocketMQ tags、`WithRoutingKey`→RabbitMQ routing key、`WithDelay`）与 `ConsumeOption`（`WithConcurrency`）统一成函数式选项；不同驱动忽略或报错未知选项。
- **连接**：`redis` 驱动复用框架已有的 go-redis 连接；其余驱动各自建连接池。Provider 读 `queue.*`，按 `driver` 实例化并 `Singleton("queue", …)`。
- **幂等**：`Message.ID` 支持业务侧去重（消费端按 ID 判重），框架不强制，避免与业务事务边界冲突。

## 3. 配置

```go
type QueueConfig struct {
    Driver      string `mapstructure:"driver"`       // redis|rocketmq|rabbitmq|nsq
    Concurrency int    `mapstructure:"concurrency"`  // 消费并发
    RetryMax    int    `mapstructure:"retry_max"`    // 最大重试，超出进死信
    Redis       RedisQueueConfig    `mapstructure:"redis"`
    RocketMQ    RocketMQConfig      `mapstructure:"rocketmq"`
    RabbitMQ    RabbitMQConfig      `mapstructure:"rabbitmq"`
    NSQ         NSQConfig           `mapstructure:"nsq"`
}

type RedisQueueConfig struct {
    Stream string `mapstructure:"stream"`   // 默认 stream key（topic 缺省时）
    Group  string `mapstructure:"group"`    // 默认消费者组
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
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-9 | 消息队列 | 自建 `Queue` 接口 + 多驱动：Redis Streams / RocketMQ / RabbitMQ / NSQ，统一重试与死信 |

## 5. 任务

- T13 消息队列：`Queue` 接口 + 统一重试/死信 + redis 驱动，验收 `go test ./queue -run 'TestRedis|TestRetryDLQ'`
- T14 队列云/独立驱动：rocketmq/rabbitmq/nsq 三驱动，验收各自单测 mock 走接口（有实例则真连往返）
