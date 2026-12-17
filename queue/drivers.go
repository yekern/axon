package queue

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
)

// ErrProbeUnverified is returned by experimental cloud/standalone drivers whose
// SDK exposes no reliable broker health check. It keeps /readyz fail-closed
// instead of reporting a false healthy status.
var ErrProbeUnverified = errors.New("queue: experimental driver probe is not verified against a real broker")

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

// Deps carries optional framework dependencies for drivers that need more than
// a redis client (e.g. the database driver needs the GORM connection).
type Deps struct {
	Redis *goredis.Client
	DB    *gorm.DB
	Env   string // app.env; production disables driver auto-migration
}

// DepsDriver is implemented by drivers that need Deps instead of only Redis.
type DepsDriver interface {
	OpenWithDeps(cfg config.QueueConfig, deps Deps) (Queue, error)
}

// defaultDrivers lists the built-in backends; each type is declared next to
// its implementation.
func defaultDrivers() []Driver {
	return []Driver{
		redisDriver{}, databaseDriver{}, syncDriver{},
		rocketmqDriver{}, rabbitmqDriver{}, nsqDriver{},
	}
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

// New builds the configured backend using the redis-only compatibility
// signature. Drivers that require extra dependencies (database) should be
// opened with NewWithDeps instead.
func New(cfg config.QueueConfig, client *goredis.Client, drivers ...Driver) (Queue, error) {
	return NewWithDeps(cfg, Deps{Redis: client}, drivers...)
}

// NewWithDeps builds the configured backend with optional framework
// dependencies (Redis client and/or GORM DB). Extra drivers extend or override
// the built-ins.
func NewWithDeps(cfg config.QueueConfig, deps Deps, drivers ...Driver) (Queue, error) {
	all := mergeDrivers(defaultDrivers(), drivers)
	for _, drv := range all {
		if drv.Name() == cfg.Driver {
			if dd, ok := drv.(DepsDriver); ok {
				return dd.OpenWithDeps(cfg, deps)
			}
			return drv.Open(cfg, deps.Redis)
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
	case "sync":
		return errors.New("queue: driver \"sync\" is for development/testing only; use a real queue driver in production")
	case "rocketmq":
		if strings.TrimSpace(cfg.RocketMQ.Endpoint) == "" {
			return fmt.Errorf("queue: driver %q has no endpoint; production requires a real instance", cfg.Driver)
		}
		ak := strings.TrimSpace(cfg.RocketMQ.AccessKey)
		sk := strings.TrimSpace(cfg.RocketMQ.SecretKey)
		if (ak == "") != (sk == "") {
			return fmt.Errorf("queue: driver %q requires access_key and secret_key to be configured together (credentials are half-configured)", cfg.Driver)
		}
	case "rabbitmq":
		if strings.TrimSpace(cfg.RabbitMQ.URL) == "" {
			return fmt.Errorf("queue: driver %q has no url; production requires a real instance", cfg.Driver)
		}
	case "nsq":
		if err := validateNSQDAddresses(cfg.NSQ.NSQD); err != nil {
			return fmt.Errorf("queue: driver %q: %w", cfg.Driver, err)
		}
	}
	return nil
}

// validateNSQDAddresses requires at least one real host:port NSQD address.
func validateNSQDAddresses(addrs []string) error {
	if len(addrs) == 0 {
		return errors.New("no nsqd; production requires a real instance")
	}
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			return errors.New("invalid nsqd list: empty address")
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || strings.TrimSpace(host) == "" {
			return fmt.Errorf("invalid nsqd address %q (want host:port)", raw)
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid nsqd address %q (invalid port)", raw)
		}
	}
	return nil
}
