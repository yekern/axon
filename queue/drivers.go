package queue

import (
	"fmt"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// Driver constructs a queue backend from its config. Name returns the value
// matched against the config's `driver` field; built-ins come from
// defaultDrivers and framework users inject custom backends via
// bootstrap.Options.QueueDrivers — interface injection, no global registry.
// Each backend lives in its own file (redis.go, rocketmq.go, …), which also
// registers its Driver.
type Driver interface {
	Name() string
	Open(cfg config.QueueConfig, client *goredis.Client) (Queue, error)
}

// defaultDrivers lists the built-in backends; each type is declared next to
// its implementation.
func defaultDrivers() []Driver {
	return []Driver{redisDriver{}, rocketmqDriver{}, rabbitmqDriver{}, nsqDriver{}}
}

// mergeDrivers overlays custom drivers on the built-ins (same name wins).
func mergeDrivers(builtin, custom []Driver) []Driver {
	if len(custom) == 0 {
		return builtin
	}
	byName := make(map[string]Driver, len(builtin)+len(custom))
	for _, d := range builtin {
		byName[d.Name()] = d
	}
	for _, d := range custom {
		byName[d.Name()] = d
	}
	out := make([]Driver, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	return out
}

// New builds the configured backend. Extra drivers extend or override the
// built-ins.
func New(cfg config.QueueConfig, client *goredis.Client, drivers ...Driver) (Queue, error) {
	all := mergeDrivers(defaultDrivers(), drivers)
	for _, drv := range all {
		if drv.Name() == cfg.Driver {
			return drv.Open(cfg, client)
		}
	}
	return nil, fmt.Errorf("queue: unsupported driver %q", cfg.Driver)
}

// CheckProduction disallows a cloud/standalone driver without an instance in
// production, so the no-instance mock never silently drops real messages.
func CheckProduction(cfg config.QueueConfig, env string) error {
	if env != "production" {
		return nil
	}
	switch cfg.Driver {
	case "rocketmq":
		if cfg.RocketMQ.Endpoint == "" {
			return fmt.Errorf("queue: driver %q has no endpoint; production requires a real instance", cfg.Driver)
		}
	case "rabbitmq":
		if cfg.RabbitMQ.URL == "" {
			return fmt.Errorf("queue: driver %q has no url; production requires a real instance", cfg.Driver)
		}
	case "nsq":
		if len(cfg.NSQ.NSQD) == 0 {
			return fmt.Errorf("queue: driver %q has no nsqd; production requires a real instance", cfg.Driver)
		}
	}
	return nil
}
