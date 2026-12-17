package cache_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

type reviewBackend struct {
	name string
	open func(t *testing.T) cache.CacheInterface
}

func reviewBackends() []reviewBackend {
	return []reviewBackend{
		{name: "memory", open: func(t *testing.T) cache.CacheInterface {
			c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{name: "ristretto", open: func(t *testing.T) cache.CacheInterface {
			c, err := cache.New(config.CacheConfig{Driver: "ristretto", DefaultTTL: time.Minute}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{name: "redis", open: func(t *testing.T) cache.CacheInterface {
			mr := miniredis.RunT(t)
			client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = client.Close() })
			c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{name: "database", open: func(t *testing.T) cache.CacheInterface {
			c, err := cache.NewWithDeps(
				config.CacheConfig{Driver: "database", DefaultTTL: time.Minute},
				cache.Deps{DB: openCacheTestDB(t), Env: "local"},
			)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}},
	}
}

func TestClearPreservesReservedNamespaces(t *testing.T) {
	ctx := context.Background()
	reserved := []string{
		cache.KeyPrefixLock + "job:42",
		cache.KeyPrefixSession + "sid-1",
		cache.KeyPrefixSessionLock + "sid-1",
		cache.KeyPrefixRefresh + "api:dTE:ZmFt:jti",
		cache.KeyPrefixPermission + "t:v1:u:api",
		cache.KeyPrefixCaptchaImage + "cid",
		cache.KeyPrefixCaptchaBehavior + "bid",
		cache.KeyPrefixNotification + "delivered:nid:sms",
		cache.KeyPrefixRateLimit + "ip:1.2.3.4",
	}
	for _, b := range reviewBackends() {
		t.Run(b.name, func(t *testing.T) {
			c := b.open(t)
			for _, key := range reserved {
				if err := c.Set(ctx, key, "keep", time.Minute); err != nil {
					t.Fatalf("Set reserved %q: %v", key, err)
				}
			}
			if err := c.Set(ctx, "biz:one", "drop", time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := c.Set(ctx, "biz:two", "drop", time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := c.Clear(ctx); err != nil {
				t.Fatalf("Clear: %v", err)
			}
			if c.Has(ctx, "biz:one") || c.Has(ctx, "biz:two") {
				t.Fatal("Clear left normal business keys behind")
			}
			for _, key := range reserved {
				v, ok := c.Get(ctx, key)
				if !ok || v != "keep" {
					t.Fatalf("Clear removed reserved key %q (value=%v, ok=%v)", key, v, ok)
				}
			}
		})
	}
}

func TestClearPreservesHeldAtomicLocks(t *testing.T) {
	ctx := context.Background()
	for _, b := range reviewBackends() {
		t.Run(b.name, func(t *testing.T) {
			c := b.open(t)
			ls, ok := c.(cache.AtomicLockStore)
			if !ok {
				t.Fatal("built-in backend must implement AtomicLockStore")
			}
			lockKey := cache.KeyPrefixLock + "order:42"
			sessionLockKey := cache.KeyPrefixSessionLock + "session-id"
			if acquired, err := ls.SetNX(ctx, lockKey, "owner-1", time.Minute); err != nil || !acquired {
				t.Fatalf("SetNX lock = %v, %v", acquired, err)
			}
			if acquired, err := ls.SetNX(ctx, sessionLockKey, "owner-2", time.Minute); err != nil || !acquired {
				t.Fatalf("SetNX session lock = %v, %v", acquired, err)
			}
			if err := c.Set(ctx, "normal", "value", time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := c.Clear(ctx); err != nil {
				t.Fatalf("Clear: %v", err)
			}
			if c.Has(ctx, "normal") {
				t.Fatal("normal key should be removed by Clear")
			}
			if acquired, err := ls.SetNX(ctx, lockKey, "owner-3", time.Minute); err != nil || acquired {
				t.Fatalf("held lock was lost after Clear (acquired=%v, err=%v)", acquired, err)
			}
			if released, err := ls.CompareAndDelete(ctx, lockKey, "owner-1"); err != nil || !released {
				t.Fatalf("held lock release after Clear = %v, %v", released, err)
			}
			if released, err := ls.CompareAndDelete(ctx, sessionLockKey, "owner-2"); err != nil || !released {
				t.Fatalf("session lock release after Clear = %v, %v", released, err)
			}
		})
	}
}

func TestBackendValueIsolation(t *testing.T) {
	ctx := context.Background()
	for _, b := range reviewBackends() {
		t.Run(b.name, func(t *testing.T) {
			c := b.open(t)
			origMap := map[string]string{"name": "alice"}
			if err := c.Set(ctx, "map:key", origMap, time.Minute); err != nil {
				t.Fatal(err)
			}
			origMap["name"] = "mutated-original"
			v, ok := c.Get(ctx, "map:key")
			if !ok {
				t.Fatal("map key missing")
			}
			gotMap, ok := v.(map[string]string)
			if !ok || gotMap["name"] != "alice" {
				t.Fatalf("Set did not isolate input map: %#v", v)
			}
			gotMap["name"] = "mutated-returned"
			v, ok = c.Get(ctx, "map:key")
			if !ok || v.(map[string]string)["name"] != "alice" {
				t.Fatalf("Get returned mutable cache reference: %#v (ok=%v)", v, ok)
			}

			origSlice := []string{"a", "b"}
			if err := c.Set(ctx, "slice:key", origSlice, time.Minute); err != nil {
				t.Fatal(err)
			}
			origSlice[0] = "mutated-original"
			v, ok = c.Get(ctx, "slice:key")
			if !ok {
				t.Fatal("slice key missing")
			}
			gotSlice, ok := v.([]string)
			if !ok || len(gotSlice) != 2 || gotSlice[0] != "a" || gotSlice[1] != "b" {
				t.Fatalf("Set did not isolate input slice: %#v", v)
			}
			gotSlice[1] = "mutated-returned"
			v, ok = c.Get(ctx, "slice:key")
			if !ok {
				t.Fatal("slice key vanished")
			}
			fresh := v.([]string)
			if fresh[0] != "a" || fresh[1] != "b" {
				t.Fatalf("Get returned shared slice: %#v", fresh)
			}
			v, ok = c.GetAndDelete(ctx, "slice:key")
			if !ok {
				t.Fatal("GetAndDelete missing")
			}
			deleted := v.([]string)
			deleted[0] = "mutated-deleted"
			if c.Has(ctx, "slice:key") {
				t.Fatal("GetAndDelete did not remove key")
			}
		})
	}
}

func TestReservedNamespaceHelpers(t *testing.T) {
	prefixes := cache.ReservedKeyPrefixes()
	if len(prefixes) == 0 {
		t.Fatal("no reserved prefixes")
	}
	for _, prefix := range prefixes {
		if !cache.IsReservedKey(prefix + "sample") {
			t.Fatalf("IsReservedKey(%q+sample) = false", prefix)
		}
	}
	if cache.IsReservedKey("user:42") {
		t.Fatal("business key treated as reserved")
	}
	prefixes[0] = "tampered:"
	if !cache.IsReservedKey(cache.KeyPrefixLock + "x") {
		t.Fatal("ReservedKeyPrefixes returned internal slice")
	}
}
