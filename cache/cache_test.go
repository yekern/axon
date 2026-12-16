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
	gob.Register(payload{}) // custom struct types need registration for gob serialization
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

func (sentinelCache) Get(context.Context, string) (any, bool)            { return "sentinel", true }
func (sentinelCache) Set(context.Context, string, any, time.Duration) error { return nil }
func (sentinelCache) Delete(context.Context, string) error                { return nil }
func (sentinelCache) Has(context.Context, string) bool                    { return true }
func (sentinelCache) GetAndDelete(context.Context, string) (any, bool)    { return nil, false }
func (sentinelCache) DeleteByPrefix(context.Context, string) error        { return nil }
func (sentinelCache) Clear(context.Context) error                         { return nil }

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
