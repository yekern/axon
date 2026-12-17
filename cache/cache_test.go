package cache_test

import (
	"context"
	"encoding/gob"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

// payload is the roundtrip fixture; registered for gob (redis backend).
type payload struct {
	Name string
	Age  int
}

func init() {
	// gob serialization (redis/database backends) needs concrete types
	// registered before first use.
	gob.Register(payload{})
}

func TestMemory(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("New memory: %v", err)
	}
	exerciseCache(t, c)

	// TTL expiry (memory backend, real time)
	ctx := context.Background()
	if err := c.Set(ctx, "ttl", "v", 30*time.Millisecond); err != nil {
		t.Fatalf("Set ttl: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if c.Has(ctx, "ttl") {
		t.Fatal("expected expired key to be gone")
	}
}

func TestRedis(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer client.Close()

	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatalf("New redis: %v", err)
	}
	exerciseCache(t, c)
}

func TestRistretto(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "ristretto", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("New ristretto: %v", err)
	}
	exerciseCache(t, c)
}

func TestUnsupportedDriver(t *testing.T) {
	if _, err := cache.New(config.CacheConfig{Driver: "nope"}, nil); err == nil {
		t.Fatal("expected error for unsupported driver")
	}
	if _, err := cache.New(config.CacheConfig{Driver: "redis"}, nil); err == nil {
		t.Fatal("expected error for redis driver without a client")
	}
}

// customDriver is a user-defined cache backend injected via New.
type customDriver struct{ name string }

func (d customDriver) Name() string { return d.name }
func (d customDriver) Open(cfg config.CacheConfig, _ *goredis.Client) (cache.CacheInterface, error) {
	return cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: cfg.DefaultTTL}, nil)
}

// TestCustomDriver verifies a framework user can inject a custom backend.
func TestCustomDriver(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "custom", DefaultTTL: time.Minute}, nil, customDriver{name: "custom"})
	if err != nil {
		t.Fatalf("New custom: %v", err)
	}
	exerciseCache(t, c)
}

// sentinelCache is a recognizable backend for the override test.
type sentinelCache struct{}

func (sentinelCache) Get(context.Context, string) (any, bool)               { return "sentinel", true }
func (sentinelCache) Set(context.Context, string, any, time.Duration) error { return nil }
func (sentinelCache) Delete(context.Context, string) error                  { return nil }
func (sentinelCache) Has(context.Context, string) bool                      { return true }
func (sentinelCache) GetAndDelete(context.Context, string) (any, bool)      { return nil, false }
func (sentinelCache) DeleteByPrefix(context.Context, string) error          { return nil }
func (sentinelCache) Clear(context.Context) error                           { return nil }

type overrideDriver struct{}

func (overrideDriver) Name() string { return "memory" }
func (overrideDriver) Open(config.CacheConfig, *goredis.Client) (cache.CacheInterface, error) {
	return sentinelCache{}, nil
}

// TestCustomDriverOverridesBuiltin verifies a custom driver with a built-in
// name replaces the built-in (mergeDrivers last-wins).
func TestCustomDriverOverridesBuiltin(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "memory"}, nil, overrideDriver{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	v, ok := c.Get(context.Background(), "x")
	if !ok || v != "sentinel" {
		t.Fatalf("override not applied: got %v,%v", v, ok)
	}
}

func exerciseCache(t *testing.T, c cache.CacheInterface) {
	t.Helper()
	ctx := context.Background()

	if _, ok := c.Get(ctx, "missing"); ok {
		t.Fatal("expected miss on empty cache")
	}
	if c.Has(ctx, "k") {
		t.Fatal("expected Has=false before Set")
	}

	if err := c.Set(ctx, "k", "hello", 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if v, ok := c.Get(ctx, "k"); !ok || v != "hello" {
		t.Fatalf("Get = %v, %v; want hello", v, ok)
	}
	if !c.Has(ctx, "k") {
		t.Fatal("expected Has=true after Set")
	}

	// struct roundtrip (gob for redis, direct for memory/ristretto)
	if err := c.Set(ctx, "obj", payload{Name: "bob", Age: 30}, 0); err != nil {
		t.Fatalf("Set obj: %v", err)
	}
	v, ok := c.Get(ctx, "obj")
	if !ok {
		t.Fatal("expected obj to exist")
	}
	p, ok := v.(payload)
	if !ok || p.Name != "bob" || p.Age != 30 {
		t.Fatalf("obj roundtrip = %#v", v)
	}

	// atomic GetAndDelete consumes the key
	if v, ok := c.GetAndDelete(ctx, "k"); !ok || v != "hello" {
		t.Fatalf("GetAndDelete = %v, %v; want hello", v, ok)
	}
	if c.Has(ctx, "k") {
		t.Fatal("expected key gone after GetAndDelete")
	}

	// Delete
	if err := c.Set(ctx, "d", "x", 0); err != nil {
		t.Fatalf("Set d: %v", err)
	}
	if err := c.Delete(ctx, "d"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if c.Has(ctx, "d") {
		t.Fatal("expected key gone after Delete")
	}

	// DeleteByPrefix
	if err := c.Set(ctx, "pre:a", 1, 0); err != nil {
		t.Fatalf("Set pre:a: %v", err)
	}
	if err := c.Set(ctx, "pre:b", 2, 0); err != nil {
		t.Fatalf("Set pre:b: %v", err)
	}
	if err := c.Set(ctx, "keep", 3, 0); err != nil {
		t.Fatalf("Set keep: %v", err)
	}
	if err := c.DeleteByPrefix(ctx, "pre:"); err != nil {
		t.Fatalf("DeleteByPrefix: %v", err)
	}
	if c.Has(ctx, "pre:a") || c.Has(ctx, "pre:b") {
		t.Fatal("prefix keys should be gone")
	}
	if !c.Has(ctx, "keep") {
		t.Fatal("non-prefix key should remain")
	}

	// Clear
	if err := c.Set(ctx, "a", 1, 0); err != nil {
		t.Fatalf("Set a: %v", err)
	}
	if err := c.Set(ctx, "b", 2, 0); err != nil {
		t.Fatalf("Set b: %v", err)
	}
	if err := c.Clear(ctx); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if c.Has(ctx, "a") || c.Has(ctx, "b") {
		t.Fatal("expected keys gone after Clear")
	}
}

func TestAtomicLockStore(t *testing.T) {
	type backend struct {
		cache       cache.CacheInterface
		advance     func(time.Duration) // miniredis TTL uses a virtual clock
		distributed bool
	}
	backends := map[string]func(t *testing.T, defaultTTL time.Duration) backend{
		"memory": func(t *testing.T, defaultTTL time.Duration) backend {
			c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: defaultTTL}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return backend{cache: c, advance: time.Sleep, distributed: false}
		},
		"redis": func(t *testing.T, defaultTTL time.Duration) backend {
			mr := miniredis.RunT(t)
			client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { client.Close() })
			c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: defaultTTL}, client)
			if err != nil {
				t.Fatal(err)
			}
			return backend{cache: c, advance: mr.FastForward, distributed: true}
		},
		"ristretto": func(t *testing.T, defaultTTL time.Duration) backend {
			c, err := cache.New(config.CacheConfig{Driver: "ristretto", DefaultTTL: defaultTTL}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return backend{cache: c, advance: time.Sleep, distributed: false}
		},
		"database": func(t *testing.T, defaultTTL time.Duration) backend {
			c, err := cache.NewWithDeps(
				config.CacheConfig{Driver: "database", DefaultTTL: defaultTTL},
				cache.Deps{DB: openCacheTestDB(t), Env: "local"},
			)
			if err != nil {
				t.Fatal(err)
			}
			return backend{cache: c, advance: time.Sleep, distributed: true}
		},
	}
	for name, mk := range backends {
		t.Run(name, func(t *testing.T) {
			b := mk(t, time.Minute)
			ls, ok := b.cache.(cache.AtomicLockStore)
			if !ok {
				t.Fatal("built-in backend must implement AtomicLockStore")
			}
			_, distributed := b.cache.(cache.DistributedLockStore)
			if distributed != b.distributed {
				t.Fatalf("DistributedLockStore = %v, want %v", distributed, b.distributed)
			}
			ctx := context.Background()
			if acquired, err := ls.SetNX(ctx, "lock", "a", time.Minute); err != nil || !acquired {
				t.Fatalf("SetNX = %v, %v", acquired, err)
			}
			if acquired, err := ls.SetNX(ctx, "lock", "b", time.Minute); err != nil || acquired {
				t.Fatalf("SetNX while held = %v, %v; want false", acquired, err)
			}
			if renewed, err := ls.CompareAndRenew(ctx, "lock", "b", time.Minute); err != nil || renewed {
				t.Fatalf("wrong owner renew = %v, %v; want false", renewed, err)
			}
			if deleted, err := ls.CompareAndDelete(ctx, "lock", "b"); err != nil || deleted {
				t.Fatalf("wrong owner delete = %v, %v; want false", deleted, err)
			}
			if renewed, err := ls.CompareAndRenew(ctx, "lock", "a", time.Minute); err != nil || !renewed {
				t.Fatalf("owner renew = %v, %v", renewed, err)
			}
			if deleted, err := ls.CompareAndDelete(ctx, "lock", "a"); err != nil || !deleted {
				t.Fatalf("owner delete = %v, %v", deleted, err)
			}
			if acquired, err := ls.SetNX(ctx, "lock", "c", time.Minute); err != nil || !acquired {
				t.Fatalf("SetNX after release = %v, %v", acquired, err)
			}

			// TTL expiry and renewal extension.
			if acquired, err := ls.SetNX(ctx, "ttl", "owner", 200*time.Millisecond); err != nil || !acquired {
				t.Fatalf("SetNX(ttl) = %v, %v", acquired, err)
			}
			b.advance(80 * time.Millisecond)
			if acquired, err := ls.SetNX(ctx, "ttl", "intruder", 200*time.Millisecond); err != nil || acquired {
				t.Fatalf("SetNX before expiry = %v, %v; want false", acquired, err)
			}
			if renewed, err := ls.CompareAndRenew(ctx, "ttl", "owner", 200*time.Millisecond); err != nil || !renewed {
				t.Fatalf("renew = %v, %v", renewed, err)
			}
			b.advance(150 * time.Millisecond) // 230ms > original 200ms, < renewed 280ms
			if acquired, err := ls.SetNX(ctx, "ttl", "intruder", 200*time.Millisecond); err != nil || acquired {
				t.Fatalf("lock lost within renewed window = %v, %v", acquired, err)
			}
			b.advance(100 * time.Millisecond) // 330ms > renewed 280ms
			if acquired, err := ls.SetNX(ctx, "ttl", "next", 200*time.Millisecond); err != nil || !acquired {
				t.Fatalf("lock did not expire = %v, %v", acquired, err)
			}

			// No-TTL lock (no default TTL): SetNX and renew with ttl 0 must agree.
			b0 := mk(t, 0)
			ls0 := b0.cache.(cache.AtomicLockStore)
			if acquired, err := ls0.SetNX(ctx, "no-ttl", "owner", 0); err != nil || !acquired {
				t.Fatalf("SetNX(no ttl) = %v, %v", acquired, err)
			}
			if renewed, err := ls0.CompareAndRenew(ctx, "no-ttl", "owner", 0); err != nil || !renewed {
				t.Fatalf("renew(no ttl) = %v, %v; want true", renewed, err)
			}
		})
	}
}
