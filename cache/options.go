package cache

import (
	"fmt"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// New builds the configured backend using the redis-only compatibility
// signature. Drivers requiring extra dependencies (database) should be opened
// with NewWithDeps instead. ttl of 0 in Set falls back to default_ttl. Extra
// drivers extend or override the built-ins.
func New(cfg config.CacheConfig, client *goredis.Client, drivers ...Driver) (CacheInterface, error) {
	return NewWithDeps(cfg, Deps{Redis: client}, drivers...)
}

// NewWithDeps builds the configured backend with optional dependencies
// (Redis client and/or GORM DB + env). Drivers that need them (database)
// implement DepsDriver.
func NewWithDeps(cfg config.CacheConfig, deps Deps, drivers ...Driver) (CacheInterface, error) {
	all := mergeDrivers(defaultDrivers(), drivers)
	for _, drv := range all {
		if drv.Name() == cfg.Driver {
			if dd, ok := drv.(DepsDriver); ok {
				return dd.OpenWithDeps(cfg, deps)
			}
			return drv.Open(cfg, deps.Redis)
		}
	}
	return nil, fmt.Errorf("cache: unsupported driver %q", cfg.Driver)
}
