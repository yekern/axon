package config

import "time"

// QueueConfig holds the message-queue backend settings.
type QueueConfig struct {
	Driver      string              `mapstructure:"driver"` // redis|database|sync|rocketmq|rabbitmq|nsq
	Concurrency int                 `mapstructure:"concurrency"`
	RetryMax    int                 `mapstructure:"retry_max"`
	Redis       RedisQueueConfig    `mapstructure:"redis"`
	Database    QueueDatabaseConfig `mapstructure:"database"`
	RocketMQ    RocketMQConfig      `mapstructure:"rocketmq"`
	RabbitMQ    RabbitMQConfig      `mapstructure:"rabbitmq"`
	NSQ         NSQConfig           `mapstructure:"nsq"`
}

// QueueDatabaseConfig holds the database-backed queue settings.
type QueueDatabaseConfig struct {
	Table        string        `mapstructure:"table"`
	PollInterval time.Duration `mapstructure:"poll_interval"`
}

// RedisQueueConfig holds the Redis Streams queue settings.
type RedisQueueConfig struct {
	Stream       string `mapstructure:"stream"`
	Group        string `mapstructure:"group"`
	StreamMaxLen int64  `mapstructure:"stream_max_len"` // per-stream MAXLEN retention; <=0 uses default 10000
}

// RocketMQConfig holds the RocketMQ queue settings.
type RocketMQConfig struct {
	Endpoint      string `mapstructure:"endpoint"`
	AccessKey     string `mapstructure:"access_key"`
	SecretKey     string `mapstructure:"secret_key"`
	ProducerGroup string `mapstructure:"producer_group"`
	ConsumerGroup string `mapstructure:"consumer_group"`
}

// RabbitMQConfig holds the RabbitMQ queue settings.
type RabbitMQConfig struct {
	URL      string `mapstructure:"url"`
	Exchange string `mapstructure:"exchange"`
}

// NSQConfig holds the NSQ queue settings.
type NSQConfig struct {
	NSQD    []string `mapstructure:"nsqd"`
	Lookupd []string `mapstructure:"lookupd"`
}
