package queue

import (
	"fmt"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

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
