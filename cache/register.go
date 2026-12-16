package cache

import (
	"errors"
	"sync"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// CacheFactory constructs a backend from config and the shared redis client
// (nil when redis is not configured — a backend that needs it rejects it).
type CacheFactory func(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error)

// cacheRegistry maps backend names to factories. Built-ins register in init();
// framework users add their own via RegisterCache — the same swappable-backend
// pattern as storage.RegisterDriver and the sms/mail driver registries.
var cacheRegistry = struct {
	sync.RWMutex
	m map[string]CacheFactory
}{m: make(map[string]CacheFactory)}

// RegisterCache registers a custom cache backend. Call it from an init() or
// before bootstrap. It panics on a duplicate name (a programming error),
// matching database/sql.Register semantics.
func RegisterCache(name string, f CacheFactory) {
	cacheRegistry.Lock()
	defer cacheRegistry.Unlock()
	if _, dup := cacheRegistry.m[name]; dup {
		panic("cache: backend " + name + " already registered")
	}
	cacheRegistry.m[name] = f
}

func init() {
	RegisterCache("memory", func(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
		return newMemoryCache(cfg.DefaultTTL), nil
	})
	RegisterCache("redis", func(cfg config.CacheConfig, client *goredis.Client) (CacheInterface, error) {
		if client == nil {
			return nil, errors.New("cache: redis driver requires a redis client")
		}
		return newRedisCache(client, cfg.DefaultTTL), nil
	})
	RegisterCache("ristretto", func(cfg config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
		return newRistrettoCache(cfg.DefaultTTL)
	})
}
