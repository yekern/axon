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

func TestErrorAwareReadsDistinguishMissAndHit(t *testing.T) {
	ctx := context.Background()
	for _, b := range reviewBackends() {
		t.Run(b.name, func(t *testing.T) {
			c := b.open(t)
			ec, ok := c.(cache.ErrorAwareCache)
			if !ok {
				t.Fatal("built-in backend must implement ErrorAwareCache")
			}
			if v, found, err := ec.GetWithError(ctx, "missing"); err != nil || found || v != nil {
				t.Fatalf("GetWithError(miss) = %v, %v, %v", v, found, err)
			}
			if found, err := ec.HasWithError(ctx, "missing"); err != nil || found {
				t.Fatalf("HasWithError(miss) = %v, %v", found, err)
			}
			if v, found, err := ec.GetAndDeleteWithError(ctx, "missing"); err != nil || found || v != nil {
				t.Fatalf("GetAndDeleteWithError(miss) = %v, %v, %v", v, found, err)
			}
			if err := c.Set(ctx, "hit", "value", time.Minute); err != nil {
				t.Fatal(err)
			}
			if v, found, err := ec.GetWithError(ctx, "hit"); err != nil || !found || v != "value" {
				t.Fatalf("GetWithError(hit) = %v, %v, %v", v, found, err)
			}
			if found, err := ec.HasWithError(ctx, "hit"); err != nil || !found {
				t.Fatalf("HasWithError(hit) = %v, %v", found, err)
			}
			if v, found, err := ec.GetAndDeleteWithError(ctx, "hit"); err != nil || !found || v != "value" {
				t.Fatalf("GetAndDeleteWithError(hit) = %v, %v, %v", v, found, err)
			}
			if found, err := ec.HasWithError(ctx, "hit"); err != nil || found {
				t.Fatalf("HasWithError(after consume) = %v, %v", found, err)
			}
		})
	}
}

func TestErrorAwareCorruptPayloadIsMissNotError(t *testing.T) {
	ctx := context.Background()

	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rc, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatal(err)
	}
	mr.Set("axon:cache:corrupt", "not-gob")
	rec := rc.(cache.ErrorAwareCache)
	if v, found, err := rec.GetWithError(ctx, "corrupt"); err != nil || found || v != nil {
		t.Fatalf("redis corrupt payload = %v, %v, %v", v, found, err)
	}
	if rc.Has(ctx, "corrupt") {
		t.Fatal("redis corrupt payload was not deleted on miss")
	}

	db := openCacheTestDB(t)
	dc, err := cache.NewWithDeps(config.CacheConfig{
		Driver: "database", DefaultTTL: time.Minute,
		Database: config.CacheDatabaseConfig{Table: "cache_entries"},
	}, cache.Deps{DB: db, Env: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO cache_entries (cache_key, payload, expires_at) VALUES (?, ?, NULL)", "corrupt-db", []byte("not-gob")).Error; err != nil {
		t.Fatal(err)
	}
	dec := dc.(cache.ErrorAwareCache)
	if v, found, err := dec.GetWithError(ctx, "corrupt-db"); err != nil || found || v != nil {
		t.Fatalf("database corrupt payload = %v, %v, %v", v, found, err)
	}
	if dc.Has(ctx, "corrupt-db") {
		t.Fatal("database corrupt payload was not deleted on miss")
	}
}

func TestErrorAwareBackendFailuresReturnError(t *testing.T) {
	ctx := context.Background()

	// Redis closed: all error-aware reads must report unavailable, not miss.
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	rc, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	rec := rc.(cache.ErrorAwareCache)
	if _, _, err := rec.GetWithError(ctx, "k"); err == nil {
		t.Fatal("closed redis GetWithError returned miss instead of error")
	}
	if _, _, err := rec.GetAndDeleteWithError(ctx, "k"); err == nil {
		t.Fatal("closed redis GetAndDeleteWithError returned miss instead of error")
	}
	if _, err := rec.HasWithError(ctx, "k"); err == nil {
		t.Fatal("closed redis HasWithError returned miss instead of error")
	}

	// Database cache table missing (production does not auto-migrate).
	db := openCacheTestDB(t)
	dc, err := cache.NewWithDeps(config.CacheConfig{
		Driver: "database", DefaultTTL: time.Minute,
		Database: config.CacheDatabaseConfig{Table: "missing_cache_entries"},
	}, cache.Deps{DB: db, Env: "production"})
	if err != nil {
		t.Fatal(err)
	}
	dec := dc.(cache.ErrorAwareCache)
	if _, _, err := dec.GetWithError(ctx, "k"); err == nil {
		t.Fatal("missing database table GetWithError returned miss instead of error")
	}
	if _, _, err := dec.GetAndDeleteWithError(ctx, "k"); err == nil {
		t.Fatal("missing database table GetAndDeleteWithError returned miss instead of error")
	}
	if _, err := dec.HasWithError(ctx, "k"); err == nil {
		t.Fatal("missing database table HasWithError returned miss instead of error")
	}

	// Database connection closed after the cache was ready.
	db2 := openCacheTestDB(t)
	dc2, err := cache.NewWithDeps(config.CacheConfig{
		Driver: "database", DefaultTTL: time.Minute,
		Database: config.CacheDatabaseConfig{Table: "cache_entries"},
	}, cache.Deps{DB: db2, Env: "local"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db2.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()
	dec2 := dc2.(cache.ErrorAwareCache)
	if _, _, err := dec2.GetWithError(ctx, "k"); err == nil {
		t.Fatal("closed database GetWithError returned miss instead of error")
	}
	if _, _, err := dec2.GetAndDeleteWithError(ctx, "k"); err == nil {
		t.Fatal("closed database GetAndDeleteWithError returned miss instead of error")
	}
	if _, err := dec2.HasWithError(ctx, "k"); err == nil {
		t.Fatal("closed database HasWithError returned miss instead of error")
	}
}
