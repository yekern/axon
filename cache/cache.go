// Package cache is the unified cache abstraction with swappable backends:
// memory, redis (sharing the go-redis client), and ristretto (cache.md).
// Each backend lives in its own file (memory.go / redis.go / ristretto.go),
// mirroring the per-driver layout used by filesystem/queue/sms/mail.
package cache

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// CacheInterface is the cache contract consumed by business code and framework
// abilities (captcha, session, permission lookup).
type CacheInterface interface {
	Get(ctx context.Context, key string) (any, bool)
	Set(ctx context.Context, key string, value any, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Has(ctx context.Context, key string) bool
	GetAndDelete(ctx context.Context, key string) (any, bool) // atomic consume
	DeleteByPrefix(ctx context.Context, prefix string) error
	Clear(ctx context.Context) error
}

// New builds the configured backend. ttl of 0 in Set falls back to the
// configured default_ttl. Extra drivers extend or override the built-ins.
func New(cfg config.CacheConfig, client *goredis.Client, drivers ...Driver) (CacheInterface, error) {
	all := mergeDrivers(defaultDrivers(), drivers)
	for _, drv := range all {
		if drv.Name() == cfg.Driver {
			return drv.Open(cfg, client)
		}
	}
	return nil, fmt.Errorf("cache: unsupported driver %q", cfg.Driver)
}
