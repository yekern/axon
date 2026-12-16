// Package cache is the unified cache abstraction with swappable backends:
// memory, redis (sharing the go-redis client), and ristretto (cache.md).
// Each backend lives in its own file (memory.go / redis.go / ristretto.go),
// mirroring the per-driver layout used by filesystem/queue/sms/mail.
package cache

import (
	"context"
	"errors"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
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
// configured default_ttl.
func New(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error) {
	cacheRegistry.RLock()
	f, ok := cacheRegistry.m[cfg.Driver]
	cacheRegistry.RUnlock()
	if !ok {
		return nil, fmt.Errorf("cache: unsupported driver %q", cfg.Driver)
	}
	return f(cfg, client)
}

// Provider binds the cache singleton. The redis backend resolves the shared
// redis client from the container lazily (registered by the redis provider).
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "cache" }

func (p *provider) Register(app container.Application) error {
	cfg := app.Config()
	app.Container().Singleton("cache", func(c *container.Container) (CacheInterface, error) {
		// Resolve the shared redis client (nil when redis is not configured);
		// only backends that need it dereference it, and reject nil themselves.
		// A real resolution failure (not absence) must not be swallowed.
		client, err := container.Resolve[*goredis.Client](c, "redis")
		if err != nil && !errors.Is(err, container.ErrNotFound) {
			return nil, fmt.Errorf("cache: resolve redis client: %w", err)
		}
		return New(cfg.Cache, client)
	})
	return nil
}

func (p *provider) Boot(app container.Application) error {
	_, err := container.Resolve[CacheInterface](app.Container(), "cache")
	return err
}
