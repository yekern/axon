package cache

import (
	"context"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// memoryItem is a cached value with an optional expiry (zero = never).
type memoryItem struct {
	value  any
	expire time.Time
}

// memoryCache is the in-memory backend: a mutex-guarded map with per-key TTL
// and lazy expiry. GetAndDelete is atomic under the same lock.
type memoryCache struct {
	mu    sync.Mutex
	items map[string]memoryItem
	ttl   time.Duration
}

func newMemoryCache(ttl time.Duration) *memoryCache {
	return &memoryCache{items: make(map[string]memoryItem), ttl: ttl}
}

// memoryDriver registers the in-memory backend.
type memoryDriver struct{}

func (memoryDriver) Name() string { return "memory" }
func (memoryDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return newMemoryCache(cfg.DefaultTTL), nil
}

func (c *memoryCache) Get(_ context.Context, key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return nil, false
	}
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		delete(c.items, key)
		return nil, false
	}
	return it.value, true
}

// sweepThreshold bounds map growth: when the map exceeds this many entries,
// Set opportunistically sweeps expired items. One-time keys that are never
// re-read are still reclaimed, so the default memory driver cannot grow
// without bound.
const sweepThreshold = 10000

func (c *memoryCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	if ttl == 0 {
		ttl = c.ttl
	}
	var expire time.Time
	if ttl > 0 {
		expire = time.Now().Add(ttl)
	}
	c.mu.Lock()
	c.items[key] = memoryItem{value: value, expire: expire}
	if len(c.items) > sweepThreshold {
		now := time.Now()
		for k, it := range c.items {
			if !it.expire.IsZero() && now.After(it.expire) {
				delete(c.items, k)
			}
		}
	}
	c.mu.Unlock()
	return nil
}

func (c *memoryCache) Delete(_ context.Context, key string) error {
	c.mu.Lock()
	delete(c.items, key)
	c.mu.Unlock()
	return nil
}

func (c *memoryCache) Has(ctx context.Context, key string) bool {
	_, ok := c.Get(ctx, key)
	return ok
}

func (c *memoryCache) GetAndDelete(_ context.Context, key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return nil, false
	}
	delete(c.items, key)
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		return nil, false
	}
	return it.value, true
}

func (c *memoryCache) DeleteByPrefix(_ context.Context, prefix string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.items {
		if strings.HasPrefix(k, prefix) {
			delete(c.items, k)
		}
	}
	return nil
}

func (c *memoryCache) Clear(_ context.Context) error {
	c.mu.Lock()
	c.items = make(map[string]memoryItem)
	c.mu.Unlock()
	return nil
}
