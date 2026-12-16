package cache

import (
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// Driver constructs a cache backend from its config. Name returns the value
// matched against the config's `driver` field; built-ins come from
// defaultDrivers and framework users inject custom backends via Options —
// interface injection instead of a global string registry. Each backend lives
// in its own file (memory.go, redis.go, ristretto.go), which also registers
// its Driver.
type Driver interface {
	Name() string
	Open(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error)
}

// defaultDrivers lists the built-in backends; each type is declared next to
// its implementation.
func defaultDrivers() []Driver {
	return []Driver{memoryDriver{}, redisDriver{}, ristrettoDriver{}}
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
