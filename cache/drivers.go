package cache

import (
	"errors"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// Driver constructs a cache backend from its config. Name returns the value
// matched against the config's `driver` field; built-ins come from
// defaultDrivers and framework users inject custom backends via Options —
// interface injection instead of a global string registry.
type Driver interface {
	Name() string
	Open(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error)
}

// Built-in backends.

type memoryDriver struct{}

func (memoryDriver) Name() string { return "memory" }
func (memoryDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return newMemoryCache(cfg.DefaultTTL), nil
}

type redisDriver struct{}

func (redisDriver) Name() string { return "redis" }
func (redisDriver) Open(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error) {
	if client == nil {
		return nil, errors.New("cache: redis driver requires a redis client")
	}
	return newRedisCache(client, cfg.DefaultTTL), nil
}

type ristrettoDriver struct{}

func (ristrettoDriver) Name() string { return "ristretto" }
func (ristrettoDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return newRistrettoCache(cfg.DefaultTTL)
}

func defaultDrivers() []Driver {
	return []Driver{memoryDriver{}, redisDriver{}, ristrettoDriver{}}
}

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
