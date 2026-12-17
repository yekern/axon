package cache

import (
	"context"
	"strings"
	"sync"
	"time"

	ttlutil "github.com/yekern/axon/cache/internal/ttl"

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
	mu         sync.Mutex
	items      map[string]memoryItem
	ttl        time.Duration
	sweepEvery time.Duration
	lastSweep  time.Time
}

func newMemoryCache(ttl time.Duration) *memoryCache {
	sweepEvery := ttl / 4
	if sweepEvery < time.Second {
		sweepEvery = time.Second
	}
	if sweepEvery > time.Minute {
		sweepEvery = time.Minute
	}
	return &memoryCache{items: make(map[string]memoryItem), ttl: ttl, sweepEvery: sweepEvery}
}

// memoryDriver registers the in-memory backend.
type memoryDriver struct{}

func (memoryDriver) Name() string { return "memory" }
func (memoryDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return newMemoryCache(cfg.DefaultTTL), nil
}

func (c *memoryCache) Get(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetWithError(ctx, key)
	return v, ok
}

func (c *memoryCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

// GetResult implements ErrorAwareReader. The in-process backends cannot hold a
// serialized corrupt payload, so reads are always hit or miss.
func (c *memoryCache) GetResult(_ context.Context, key string) ReadResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return ReadResult{Status: ReadMiss}
	}
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		delete(c.items, key)
		return ReadResult{Status: ReadMiss}
	}
	return ReadResult{Status: ReadHit, Value: cloneCacheValue(it.value)}
}

// sweepThreshold bounds map growth: when the map exceeds this many entries,
// Set opportunistically sweeps expired items. One-time keys that are never
// re-read are still reclaimed, so the default memory driver cannot grow
// without bound.
const sweepThreshold = 10000

func (c *memoryCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	value = cloneCacheValue(value)
	if ttl == 0 {
		ttl = c.ttl
	}
	var expire time.Time
	if ttl > 0 {
		expire = time.Now().Add(ttl)
	}
	now := time.Now()
	c.mu.Lock()
	c.items[key] = memoryItem{value: value, expire: expire}
	// Amortize the full-map sweep by time (not just write count): once the map
	// is large, scanning every 256 writes is still O(n) per 256 writes and can
	// dominate under a large working set.
	if len(c.items) > sweepThreshold && (c.lastSweep.IsZero() || now.Sub(c.lastSweep) >= c.sweepEvery) {
		for k, it := range c.items {
			if !it.expire.IsZero() && now.After(it.expire) {
				delete(c.items, k)
			}
		}
		c.lastSweep = now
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
	ok, _ := c.HasWithError(ctx, key)
	return ok
}

func (c *memoryCache) HasResult(ctx context.Context, key string) (bool, error) {
	return c.HasWithError(ctx, key)
}

func (c *memoryCache) HasWithError(_ context.Context, key string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return false, nil
	}
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		delete(c.items, key)
		return false, nil
	}
	return true, nil
}

func (c *memoryCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetAndDeleteWithError(ctx, key)
	return v, ok
}

func (c *memoryCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetAndDeleteResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *memoryCache) GetAndDeleteResult(_ context.Context, key string) ReadResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return ReadResult{Status: ReadMiss}
	}
	delete(c.items, key)
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		return ReadResult{Status: ReadMiss}
	}
	return ReadResult{Status: ReadHit, Value: cloneCacheValue(it.value)}
}

// --- atomic lock capability (AtomicLockStore) ------------------------------

// normalizeTTL applies the backend default and clamps negative durations to 0
// (no expiry) so all backends agree on the meaning of non-positive TTLs.
func (c *memoryCache) normalizeTTL(ttl time.Duration) time.Duration {
	return ttlutil.Normalize(ttl, c.ttl)
}

func (c *memoryCache) SetNX(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if it, ok := c.items[key]; ok {
		if it.expire.IsZero() || !time.Now().After(it.expire) {
			return false, nil
		}
	}
	var expire time.Time
	if ttl > 0 {
		expire = time.Now().Add(ttl)
	}
	c.items[key] = memoryItem{value: value, expire: expire}
	return true, nil
}

func (c *memoryCache) CompareAndDelete(_ context.Context, key, value string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return false, nil
	}
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		delete(c.items, key)
		return false, nil
	}
	if s, ok := it.value.(string); !ok || s != value {
		return false, nil
	}
	delete(c.items, key)
	return true, nil
}

func (c *memoryCache) CompareAndRenew(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return false, nil
	}
	if !it.expire.IsZero() && time.Now().After(it.expire) {
		delete(c.items, key)
		return false, nil
	}
	if s, ok := it.value.(string); !ok || s != value {
		return false, nil
	}
	if ttl > 0 {
		it.expire = time.Now().Add(ttl)
	} else {
		it.expire = time.Time{}
	}
	c.items[key] = it
	return true, nil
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
	for key := range c.items {
		if !IsReservedKey(key) {
			delete(c.items, key)
		}
	}
	c.mu.Unlock()
	return nil
}
