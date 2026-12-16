package cache

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/dgraph-io/ristretto"
)

// ristrettoCache is the ristretto backend. ristretto writes through an async
// buffer, so Set/Delete flush via Wait() to honor the synchronous
// CacheInterface contract; GetAndDelete is serialized under a mutex.
type ristrettoCache struct {
	mu     sync.Mutex
	client *ristretto.Cache
	keys   sync.Map // key index: ristretto cannot iterate; we track keys for DeleteByPrefix
	ttl    time.Duration
}

func newRistrettoCache(ttl time.Duration) (*ristrettoCache, error) {
	r, err := ristretto.NewCache(&ristretto.Config{
		NumCounters: 1e7,
		MaxCost:     1 << 30,
		BufferItems: 64,
	})
	if err != nil {
		return nil, err
	}
	return &ristrettoCache{client: r, ttl: ttl}, nil
}

func (c *ristrettoCache) Get(_ context.Context, key string) (any, bool) {
	return c.client.Get(key)
}

func (c *ristrettoCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	if ttl == 0 {
		ttl = c.ttl
	}
	c.client.SetWithTTL(key, value, 1, ttl)
	c.client.Wait()
	c.keys.Store(key, struct{}{})
	return nil
}

func (c *ristrettoCache) Delete(_ context.Context, key string) error {
	c.client.Del(key)
	c.client.Wait()
	c.keys.Delete(key)
	return nil
}

func (c *ristrettoCache) Has(ctx context.Context, key string) bool {
	_, ok := c.Get(ctx, key)
	return ok
}

func (c *ristrettoCache) GetAndDelete(_ context.Context, key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.client.Get(key)
	if ok {
		c.client.Del(key)
	}
	return v, ok
}

func (c *ristrettoCache) DeleteByPrefix(_ context.Context, prefix string) error {
	c.keys.Range(func(k, _ any) bool {
		s, _ := k.(string)
		if strings.HasPrefix(s, prefix) {
			c.client.Del(s)
			c.keys.Delete(s)
		}
		return true
	})
	c.client.Wait()
	return nil
}

func (c *ristrettoCache) Clear(_ context.Context) error {
	c.client.Clear()
	c.keys = sync.Map{}
	return nil
}
