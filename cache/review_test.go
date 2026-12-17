package cache_test

import (
	"context"
	"errors"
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

func TestReadResultContractAcrossBackends(t *testing.T) {
	ctx := context.Background()
	for _, b := range reviewBackends() {
		t.Run(b.name, func(t *testing.T) {
			c := b.open(t)
			if _, ok := c.(cache.ErrorAwareReader); !ok {
				t.Fatal("built-in backend must implement ErrorAwareReader")
			}
			if r := cache.Fetch(ctx, c, "missing"); r.Status != cache.ReadMiss || r.Value != nil || r.Err != nil {
				t.Fatalf("Fetch(miss) = %+v", r)
			}
			if r := cache.FetchAndDelete(ctx, c, "missing"); r.Status != cache.ReadMiss {
				t.Fatalf("FetchAndDelete(miss) = %+v", r)
			}
			if found, err := cache.HasChecked(ctx, c, "missing"); err != nil || found {
				t.Fatalf("HasChecked(miss) = %v, %v", found, err)
			}

			orig := map[string]string{"name": "alice"}
			if err := c.Set(ctx, "hit", orig, time.Minute); err != nil {
				t.Fatal(err)
			}
			orig["name"] = "mutated"
			r := cache.Fetch(ctx, c, "hit")
			if r.Status != cache.ReadHit || r.Err != nil {
				t.Fatalf("Fetch(hit) = %+v", r)
			}
			got, ok := r.Value.(map[string]string)
			if !ok || got["name"] != "alice" {
				t.Fatalf("Fetch(hit) value = %#v", r.Value)
			}
			got["name"] = "mutated-result"
			r = cache.Fetch(ctx, c, "hit")
			if r.Status != cache.ReadHit || r.Value.(map[string]string)["name"] != "alice" {
				t.Fatalf("Fetch returned mutable shared value: %+v", r)
			}
			if found, err := cache.HasChecked(ctx, c, "hit"); err != nil || !found {
				t.Fatalf("HasChecked(hit) = %v, %v", found, err)
			} else if rr, ok := c.(cache.ErrorAwareReader); !ok {
				t.Fatal("missing reader")
			} else if found, err := rr.HasResult(ctx, "hit"); err != nil || !found {
				t.Fatalf("HasResult(hit) = %v, %v", found, err)
			}
			if r := cache.FetchAndDelete(ctx, c, "hit"); r.Status != cache.ReadHit || r.Value.(map[string]string)["name"] != "alice" {
				t.Fatalf("FetchAndDelete(hit) = %+v", r)
			}
			if r := cache.Fetch(ctx, c, "hit"); r.Status != cache.ReadMiss {
				t.Fatalf("Fetch(after consume) = %+v", r)
			}
		})
	}
}

func TestReadResultCorruptStatusAcrossSerializedBackends(t *testing.T) {
	ctx := context.Background()

	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	rc, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatal(err)
	}
	mr.Set("axon:cache:corrupt-get", "not-gob")
	if r := cache.Fetch(ctx, rc, "corrupt-get"); r.Status != cache.ReadCorrupt || r.Value != nil || r.Err == nil {
		t.Fatalf("redis Fetch(corrupt) = %+v", r)
	}
	if rc.Has(ctx, "corrupt-get") {
		t.Fatal("redis corrupt payload was not deleted")
	}
	mr.Set("axon:cache:corrupt-consumed", "not-gob")
	if r := cache.FetchAndDelete(ctx, rc, "corrupt-consumed"); r.Status != cache.ReadCorrupt || r.Err == nil {
		t.Fatalf("redis FetchAndDelete(corrupt) = %+v", r)
	}
	if rc.Has(ctx, "corrupt-consumed") {
		t.Fatal("redis corrupt consumed payload was not deleted")
	}

	db := openCacheTestDB(t)
	dc, err := cache.NewWithDeps(config.CacheConfig{
		Driver: "database", DefaultTTL: time.Minute,
		Database: config.CacheDatabaseConfig{Table: "cache_entries"},
	}, cache.Deps{DB: db, Env: "local"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"corrupt-db-get", "corrupt-db-consumed"} {
		if err := db.Exec("INSERT INTO cache_entries (cache_key, payload, expires_at) VALUES (?, ?, NULL)",
			key, []byte("not-gob")).Error; err != nil {
			t.Fatal(err)
		}
	}
	if r := cache.Fetch(ctx, dc, "corrupt-db-get"); r.Status != cache.ReadCorrupt || r.Err == nil {
		t.Fatalf("database Fetch(corrupt) = %+v", r)
	}
	if dc.Has(ctx, "corrupt-db-get") {
		t.Fatal("database corrupt payload was not deleted")
	}
	if r := cache.FetchAndDelete(ctx, dc, "corrupt-db-consumed"); r.Status != cache.ReadCorrupt || r.Err == nil {
		t.Fatalf("database FetchAndDelete(corrupt) = %+v", r)
	}
	if dc.Has(ctx, "corrupt-db-consumed") {
		t.Fatal("database corrupt consumed payload was not deleted")
	}
}

func TestReadResultUnavailableStatus(t *testing.T) {
	ctx := context.Background()

	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	rc, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	if r := cache.Fetch(ctx, rc, "k"); r.Status != cache.ReadUnavailable || r.Err == nil {
		t.Fatalf("closed redis Fetch = %+v", r)
	}
	if r := cache.FetchAndDelete(ctx, rc, "k"); r.Status != cache.ReadUnavailable || r.Err == nil {
		t.Fatalf("closed redis FetchAndDelete = %+v", r)
	}
	if _, err := cache.HasChecked(ctx, rc, "k"); err == nil {
		t.Fatal("closed redis HasChecked returned miss instead of error")
	}

	db := openCacheTestDB(t)
	dc, err := cache.NewWithDeps(config.CacheConfig{
		Driver: "database", DefaultTTL: time.Minute,
		Database: config.CacheDatabaseConfig{Table: "missing_cache_entries"},
	}, cache.Deps{DB: db, Env: "production"})
	if err != nil {
		t.Fatal(err)
	}
	if r := cache.Fetch(ctx, dc, "k"); r.Status != cache.ReadUnavailable || r.Err == nil {
		t.Fatalf("missing-table database Fetch = %+v", r)
	}
	if r := cache.FetchAndDelete(ctx, dc, "k"); r.Status != cache.ReadUnavailable || r.Err == nil {
		t.Fatalf("missing-table database FetchAndDelete = %+v", r)
	}
	if _, err := cache.HasChecked(ctx, dc, "k"); err == nil {
		t.Fatal("missing-table database HasChecked returned miss instead of error")
	}
}

type legacyOnlyCache struct {
	cache.CacheInterface
}

func (l legacyOnlyCache) Get(ctx context.Context, key string) (any, bool) {
	return l.CacheInterface.Get(ctx, key)
}

type oldErrorAwareCache struct {
	legacyOnlyCache
	getErr error
}

func (c oldErrorAwareCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	v, ok := c.CacheInterface.Get(ctx, key)
	return v, ok, nil
}

func (c oldErrorAwareCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	v, ok := c.CacheInterface.GetAndDelete(ctx, key)
	return v, ok, nil
}

func (c oldErrorAwareCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if c.getErr != nil {
		return false, c.getErr
	}
	return c.CacheInterface.Has(ctx, key), nil
}

func TestLegacyCacheAdapterAndDriverFallback(t *testing.T) {
	ctx := context.Background()
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	legacy := legacyOnlyCache{CacheInterface: base}
	if _, ok := any(legacy).(cache.ErrorAwareReader); ok {
		t.Fatal("legacy-only cache unexpectedly implements ErrorAwareReader")
	}
	if r := cache.Fetch(ctx, legacy, "missing"); r.Status != cache.ReadMiss {
		t.Fatalf("legacy Fetch(miss) = %+v", r)
	}
	if err := legacy.Set(ctx, "k", "v", time.Minute); err != nil {
		t.Fatal(err)
	}
	if r := cache.Fetch(ctx, legacy, "k"); r.Status != cache.ReadHit || r.Value != "v" {
		t.Fatalf("legacy Fetch(hit) = %+v", r)
	}
	if found, err := cache.HasChecked(ctx, legacy, "k"); err != nil || !found {
		t.Fatalf("legacy HasChecked = %v, %v", found, err)
	}

	adapter := cache.AsErrorAwareReader(legacy)
	var _ cache.ErrorAwareReader = adapter
	var _ cache.ErrorAwareCache = cache.LegacyCacheAdapter{}
	if r := adapter.GetResult(ctx, "k"); r.Status != cache.ReadHit || r.Value != "v" {
		t.Fatalf("adapter GetResult = %+v", r)
	}
	if r := adapter.GetAndDeleteResult(ctx, "k"); r.Status != cache.ReadHit || r.Value != "v" {
		t.Fatalf("adapter GetAndDeleteResult = %+v", r)
	}
	if r := adapter.GetResult(ctx, "k"); r.Status != cache.ReadMiss {
		t.Fatalf("adapter GetResult(after consume) = %+v", r)
	}
	oldErr := errors.New("legacy backend down")
	old := oldErrorAwareCache{legacyOnlyCache: legacy, getErr: oldErr}
	if r := cache.Fetch(ctx, old, "k"); r.Status != cache.ReadUnavailable || !errors.Is(r.Err, oldErr) {
		t.Fatalf("old ErrorAwareCache Fetch = %+v, want unavailable wrapping %v", r, oldErr)
	}
}

func TestReadStatusStrings(t *testing.T) {
	want := map[cache.ReadStatus]string{
		cache.ReadMiss:        "miss",
		cache.ReadHit:         "hit",
		cache.ReadCorrupt:     "corrupt",
		cache.ReadUnavailable: "unavailable",
	}
	for status, text := range want {
		if got := status.String(); got != text {
			t.Fatalf("ReadStatus(%d).String() = %q, want %q", status, got, text)
		}
		r := cache.ReadResult{Status: status}
		if r.Found() != (status == cache.ReadHit) || r.Miss() != (status == cache.ReadMiss) ||
			r.Corrupt() != (status == cache.ReadCorrupt) || r.Unavailable() != (status == cache.ReadUnavailable) {
			t.Fatalf("ReadResult helpers wrong for status %s", status)
		}
	}
}
