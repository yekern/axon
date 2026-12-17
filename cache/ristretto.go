package cache

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	ttlutil "github.com/yekern/axon/cache/internal/ttl"

	"github.com/dgraph-io/ristretto"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// ristrettoCache is the ristretto backend. ristretto writes through an async
// buffer, so every mutating op flushes via Wait() to honor the synchronous
// CacheInterface contract. All mutations are serialized under c.mu so that
// GetAndDelete is a true atomic consume, DeleteByPrefix/Clear cannot race with
// a concurrent Set, and the key index stays consistent with the cache.
type ristrettoCache struct {
	mu     sync.Mutex
	client *ristretto.Cache
	keys   map[string]time.Time // key index with expiry (zero = no expiry); ristretto cannot iterate
	ttl    time.Duration
	writes uint64
}

func newRistrettoCache(ttl time.Duration) (*ristrettoCache, error) {
	r, err := ristretto.NewCache(&ristretto.Config{
		NumCounters: 1e7,
		MaxCost:     1 << 30, // byte budget; writes use an approximate value size as cost
		BufferItems: 64,
	})
	if err != nil {
		return nil, err
	}
	return &ristrettoCache{client: r, keys: make(map[string]time.Time), ttl: ttl}, nil
}

// valueCost estimates a cached value's memory footprint in bytes so MaxCost
// behaves as a byte budget (a constant cost of 1 would allow ~1e9 items).
func valueCost(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 1
	case string:
		return int64(len(x)) + 16
	case []byte:
		return int64(len(x)) + 16
	default:
		return 64
	}
}

// ristrettoDriver registers the ristretto backend.
type ristrettoDriver struct{}

func (ristrettoDriver) Name() string { return "ristretto" }
func (ristrettoDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return newRistrettoCache(cfg.DefaultTTL)
}

func (c *ristrettoCache) Get(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetWithError(ctx, key)
	return v, ok
}

func (c *ristrettoCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *ristrettoCache) GetResult(_ context.Context, key string) ReadResult {
	v, ok := c.client.Get(key)
	if !ok {
		c.mu.Lock()
		if _, tracked := c.keys[key]; tracked {
			if _, live := c.client.Get(key); !live {
				delete(c.keys, key)
			}
		}
		c.mu.Unlock()
	}
	if ok {
		return ReadResult{Status: ReadHit, Value: cloneCacheValue(v)}
	}
	return ReadResult{Status: ReadMiss}
}

func (c *ristrettoCache) recordKeyLocked(key string, ttl time.Duration) {
	if ttl > 0 {
		c.keys[key] = time.Now().Add(ttl)
	} else {
		c.keys[key] = time.Time{}
	}
	c.writes++
	if c.writes%256 == 0 {
		c.pruneLocked(time.Now())
	}
}

func (c *ristrettoCache) pruneLocked(now time.Time) {
	for k, exp := range c.keys {
		if !exp.IsZero() && !exp.After(now) {
			c.client.Del(k)
			delete(c.keys, k)
			continue
		}
		if _, ok := c.client.Get(k); !ok {
			delete(c.keys, k)
		}
	}
}

func (c *ristrettoCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	value = cloneCacheValue(value)
	ttl = c.normalizeTTL(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.client.SetWithTTL(key, value, valueCost(value), ttl) {
		return fmt.Errorf("cache: ristretto rejected set for %q", key)
	}
	c.client.Wait()
	if _, ok := c.client.Get(key); !ok {
		delete(c.keys, key)
		return fmt.Errorf("cache: ristretto dropped set for %q", key)
	}
	c.recordKeyLocked(key, ttl)
	return nil
}

func (c *ristrettoCache) Delete(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.client.Del(key)
	c.client.Wait()
	delete(c.keys, key)
	return nil
}

func (c *ristrettoCache) Has(ctx context.Context, key string) bool {
	ok, _ := c.HasWithError(ctx, key)
	return ok
}

func (c *ristrettoCache) HasResult(ctx context.Context, key string) (bool, error) {
	return c.HasWithError(ctx, key)
}

func (c *ristrettoCache) HasWithError(ctx context.Context, key string) (bool, error) {
	_, ok := c.Get(ctx, key)
	return ok, nil
}

func (c *ristrettoCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetAndDeleteWithError(ctx, key)
	return v, ok
}

func (c *ristrettoCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetAndDeleteResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *ristrettoCache) GetAndDeleteResult(_ context.Context, key string) ReadResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.client.Get(key)
	if ok {
		c.client.Del(key)
		c.client.Wait()
		delete(c.keys, key)
		return ReadResult{Status: ReadHit, Value: cloneCacheValue(v)}
	}
	return ReadResult{Status: ReadMiss}
}

// --- atomic lock capability (AtomicLockStore) ------------------------------

// normalizeTTL applies the backend default and clamps negative durations to 0
// (no expiry) so all backends agree on the meaning of non-positive TTLs.
func (c *ristrettoCache) normalizeTTL(ttl time.Duration) time.Duration {
	return ttlutil.Normalize(ttl, c.ttl)
}

// setStringChecked writes a string and verifies it is retrievable: ristretto's
// admission policy can silently drop a new key even when SetWithTTL returns
// true, so a lock must not report success without checking.
func (c *ristrettoCache) setStringChecked(key, value string, ttl time.Duration) error {
	if !c.client.SetWithTTL(key, value, valueCost(value), ttl) {
		return fmt.Errorf("cache: ristretto rejected set for %q", key)
	}
	c.client.Wait()
	v, ok := c.client.Get(key)
	if !ok {
		return fmt.Errorf("cache: ristretto rejected set for %q", key)
	}
	if s, ok := v.(string); !ok || s != value {
		return fmt.Errorf("cache: ristretto value mismatch for %q", key)
	}
	c.recordKeyLocked(key, ttl)
	return nil
}

func (c *ristrettoCache) SetNX(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.client.Get(key); ok {
		return false, nil
	}
	if err := c.setStringChecked(key, value, ttl); err != nil {
		return false, err
	}
	return true, nil
}

func (c *ristrettoCache) CompareAndDelete(_ context.Context, key, value string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.client.Get(key)
	if !ok {
		return false, nil
	}
	if s, ok := v.(string); !ok || s != value {
		return false, nil
	}
	c.client.Del(key)
	c.client.Wait()
	delete(c.keys, key)
	return true, nil
}

func (c *ristrettoCache) CompareAndRenew(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	ttl = c.normalizeTTL(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.client.Get(key)
	if !ok {
		return false, nil
	}
	if s, ok := v.(string); !ok || s != value {
		return false, nil
	}
	if err := c.setStringChecked(key, value, ttl); err != nil {
		return false, err
	}
	return true, nil
}

func (c *ristrettoCache) DeleteByPrefix(_ context.Context, prefix string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.keys {
		if strings.HasPrefix(k, prefix) {
			c.client.Del(k)
			delete(c.keys, k)
		}
	}
	c.client.Wait()
	return nil
}

func (c *ristrettoCache) Clear(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.keys {
		if IsReservedKey(key) {
			continue
		}
		c.client.Del(key)
		delete(c.keys, key)
	}
	c.client.Wait()
	return nil
}

// Close stops ristretto's background goroutines and releases its resources.
func (c *ristrettoCache) Close() {
	c.client.Close()
}
