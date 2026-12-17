package cache

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	ttlutil "github.com/yekern/axon/cache/internal/ttl"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
)

const (
	defaultCacheTable = "cache_entries"
	cacheSweepEvery   = 256
)

var cacheTableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type cacheEntry struct {
	Key       string     `gorm:"primaryKey;size:191;column:cache_key"`
	Payload   []byte     `gorm:"not null"`
	ExpiresAt *time.Time `gorm:"index"`
}

// databaseCache stores gob-encoded values in a SQL table, optionally expiring
// them via expires_at. It implements CacheInterface and AtomicLockStore using
// conditional SQL (upsert/do-nothing + conditional update/delete).
type databaseCache struct {
	db    *gorm.DB
	table string
	ttl   time.Duration
	ready atomic.Bool
	ops   atomic.Uint64
}

func normalizeCacheTable(raw string) (string, error) {
	table := strings.TrimSpace(raw)
	if table == "" {
		table = defaultCacheTable
	}
	if !cacheTableName.MatchString(table) {
		return "", fmt.Errorf("cache: invalid database cache table %q", table)
	}
	return table, nil
}

// EnsureDatabaseCacheTable creates/updates the database cache table using the
// framework's GORM migrator. It is called by `axon migrate` (production path)
// and by the driver itself in non-production environments. It is idempotent.
func EnsureDatabaseCacheTable(db *gorm.DB, table string) error {
	if db == nil {
		return errors.New("cache: database driver requires a database connection")
	}
	name, err := normalizeCacheTable(table)
	if err != nil {
		return err
	}
	if err := db.Table(name).AutoMigrate(&cacheEntry{}); err != nil {
		return fmt.Errorf("cache: migrate database cache table %s: %w", name, err)
	}
	// MySQL's default collation is case/accent-insensitive; force a binary
	// collation so cache keys (and substr prefix comparisons) are byte-exact
	// like the other backends. sqlite/postgres compare bytes already.
	if db.Dialector.Name() == "mysql" {
		stmt := fmt.Sprintf("ALTER TABLE `%s` MODIFY COLUMN `cache_key` varchar(191) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL", name)
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("cache: migrate database cache table %s binary collation: %w", name, err)
		}
	}
	return nil
}

func newDatabaseCache(cfg config.CacheConfig, db *gorm.DB, env string) (*databaseCache, error) {
	if db == nil {
		return nil, errors.New("cache: database driver requires a database connection")
	}
	table, err := normalizeCacheTable(cfg.Database.Table)
	if err != nil {
		return nil, err
	}
	c := &databaseCache{db: db, table: table, ttl: cfg.DefaultTTL}
	if env != "production" {
		if err := EnsureDatabaseCacheTable(db, table); err != nil {
			return nil, err
		}
		c.ready.Store(true)
	} else if db.Migrator().HasTable(table) {
		c.ready.Store(true)
	}
	return c, nil
}

func (c *databaseCache) checkTable() error {
	if c.ready.Load() {
		return nil
	}
	if !c.db.Migrator().HasTable(c.table) {
		return fmt.Errorf("cache: database table %q does not exist; run `axon migrate`", c.table)
	}
	c.ready.Store(true)
	return nil
}

func normalizeCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (c *databaseCache) normalizeTTL(ttl time.Duration) time.Duration {
	return ttlutil.Normalize(ttl, c.ttl)
}

func expiryAt(now time.Time, ttl time.Duration) *time.Time {
	if ttl <= 0 {
		return nil
	}
	t := now.Add(ttl)
	return &t
}

func (c *databaseCache) sweep(ctx context.Context) {
	if c.ops.Add(1)%cacheSweepEvery != 0 {
		return
	}
	_ = c.db.WithContext(ctx).Table(c.table).
		Where("expires_at IS NOT NULL AND expires_at <= ?", time.Now()).
		Delete(&cacheEntry{}).Error
}

// databaseDriver uses the framework database connection injected through
// Deps.DB (bootstrap passes app.DB() via NewWithDeps).
type databaseDriver struct{}

func (databaseDriver) Name() string { return "database" }
func (databaseDriver) Open(_ config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return nil, errors.New("cache: database driver requires a database connection (use cache.NewWithDeps)")
}

func (databaseDriver) OpenWithDeps(cfg config.CacheConfig, deps Deps) (CacheInterface, error) {
	return newDatabaseCache(cfg, deps.DB, deps.Env)
}
