package cache_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

var cacheTestDBSeq atomic.Uint64

func openCacheTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:cache-test-%d?mode=memory&cache=shared", cacheTestDBSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func TestDatabase(t *testing.T) {
	db := openCacheTestDB(t)
	c, err := cache.NewWithDeps(config.CacheConfig{
		Driver:     "database",
		DefaultTTL: time.Minute,
		Database:   config.CacheDatabaseConfig{Table: "cache_entries"},
	}, cache.Deps{DB: db, Env: "local"})
	if err != nil {
		t.Fatalf("New database: %v", err)
	}
	exerciseCache(t, c)

	// TTL expiry.
	ctx := context.Background()
	if err := c.Set(ctx, "ttl", "v", 40*time.Millisecond); err != nil {
		t.Fatalf("Set ttl: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	if c.Has(ctx, "ttl") {
		t.Fatal("expected expired key to be gone")
	}
	if _, ok := c.Get(ctx, "ttl"); ok {
		t.Fatal("expected expired Get miss")
	}

	// Upsert overwrite: value and TTL transitions (short TTL -> default TTL).
	if err := c.Set(ctx, "over", "v1", 40*time.Millisecond); err != nil {
		t.Fatalf("Set over v1: %v", err)
	}
	if err := c.Set(ctx, "over", "v2", 0); err != nil {
		t.Fatalf("Set over v2: %v", err)
	}
	time.Sleep(80 * time.Millisecond) // past the first TTL, within default TTL
	if v, ok := c.Get(ctx, "over"); !ok || v != "v2" {
		t.Fatalf("upsert overwrite = %v, %v", v, ok)
	}

	// GetAndDelete consumes undecodable payloads instead of leaving Has=true.
	if err := db.Table("cache_entries").Create(&struct {
		Key       string     `gorm:"column:cache_key;primaryKey"`
		Payload   []byte     `gorm:"column:payload"`
		ExpiresAt *time.Time `gorm:"column:expires_at"`
	}{Key: "corrupt", Payload: []byte("not-gob")}).Error; err != nil {
		t.Fatalf("insert corrupt: %v", err)
	}
	if _, ok := c.GetAndDelete(ctx, "corrupt"); ok {
		t.Fatal("corrupt payload should miss")
	}
	if c.Has(ctx, "corrupt") {
		t.Fatal("corrupt payload should be consumed (deleted)")
	}

	// Atomic GetAndDelete: exactly one concurrent caller consumes the key.
	if err := c.Set(ctx, "once", "value", 0); err != nil {
		t.Fatalf("Set once: %v", err)
	}
	const workers = 12
	var wg sync.WaitGroup
	var winners atomic.Int32
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, ok := c.GetAndDelete(ctx, "once"); ok && v == "value" {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("GetAndDelete winners = %d, want 1", winners.Load())
	}

	// Custom table + invalid identifier rejection.
	db2 := openCacheTestDB(t)
	c2, err := cache.NewWithDeps(config.CacheConfig{
		Driver:   "database",
		Database: config.CacheDatabaseConfig{Table: "custom_cache"},
	}, cache.Deps{DB: db2, Env: "local"})
	if err != nil {
		t.Fatalf("custom table cache: %v", err)
	}
	if !db2.Migrator().HasTable("custom_cache") {
		t.Fatalf("custom cache table not created")
	}
	if err := c2.Set(ctx, "k", "v", 0); err != nil {
		t.Fatalf("custom table Set: %v", err)
	}
	if v, ok := c2.Get(ctx, "k"); !ok || v != "v" {
		t.Fatalf("custom table Get = %v, %v", v, ok)
	}
	if err := c2.Delete(ctx, "k"); err != nil {
		t.Fatalf("custom table Delete: %v", err)
	}
	if c2.Has(ctx, "k") {
		t.Fatal("custom table key should be deleted")
	}
	if err := c2.Set(ctx, "p:a", 1, 0); err != nil {
		t.Fatalf("custom table Set prefix: %v", err)
	}
	if err := c2.Clear(ctx); err != nil {
		t.Fatalf("custom table Clear: %v", err)
	}
	if c2.Has(ctx, "p:a") {
		t.Fatal("custom table Clear should remove keys")
	}
	if _, err := cache.NewWithDeps(config.CacheConfig{
		Driver:   "database",
		Database: config.CacheDatabaseConfig{Table: "cache; DROP TABLE users"},
	}, cache.Deps{DB: db2, Env: "local"}); err == nil {
		t.Fatal("invalid table name should fail")
	}
}

func TestDatabaseDriverAndProduction(t *testing.T) {
	if _, err := cache.NewWithDeps(config.CacheConfig{Driver: "database"}, cache.Deps{}); err == nil {
		t.Fatal("database driver without DB should error")
	}
	if _, err := cache.New(config.CacheConfig{Driver: "database"}, nil); err == nil {
		t.Fatal("database driver through redis-only New should error")
	}

	// Production does not auto-migrate; `axon migrate` ensures the table.
	db := openCacheTestDB(t)
	cfg := config.CacheConfig{
		Driver:     "database",
		DefaultTTL: time.Minute,
		Database:   config.CacheDatabaseConfig{Table: "prod_cache_entries"},
	}
	c, err := cache.NewWithDeps(cfg, cache.Deps{DB: db, Env: "production"})
	if err != nil {
		t.Fatalf("production open: %v", err)
	}
	if db.Migrator().HasTable("prod_cache_entries") {
		t.Fatal("production open must not auto-migrate the cache table")
	}
	ctx := context.Background()
	if err := c.Set(ctx, "k", "v", 0); err == nil || !strings.Contains(err.Error(), "axon migrate") {
		t.Fatalf("Set before migrate err = %v", err)
	}
	if _, ok := c.Get(ctx, "k"); ok {
		t.Fatal("Get before migrate should miss")
	}
	if err := cache.EnsureDatabaseCacheTable(db, "prod_cache_entries"); err != nil {
		t.Fatalf("EnsureDatabaseCacheTable: %v", err)
	}
	if err := c.Set(ctx, "k", "v", 0); err != nil {
		t.Fatalf("Set after migrate: %v", err)
	}
	if v, ok := c.Get(ctx, "k"); !ok || v != "v" {
		t.Fatalf("Get after migrate = %v, %v", v, ok)
	}

	// sanity: errors.Is-friendly missing DB path.
	if _, err := cache.NewWithDeps(cfg, cache.Deps{DB: nil, Env: "local"}); err == nil {
		t.Fatal("nil DB should fail")
	}
}
