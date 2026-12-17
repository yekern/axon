package cache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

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
	if ttl == 0 {
		ttl = c.ttl
	}
	if ttl < 0 {
		return 0
	}
	return ttl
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

func (c *databaseCache) Get(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetWithError(ctx, key)
	return v, ok
}

func (c *databaseCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *databaseCache) GetResult(ctx context.Context, key string) ReadResult {
	if err := c.checkTable(); err != nil {
		return ReadResult{Status: ReadUnavailable, Err: err}
	}
	ctx = normalizeCtx(ctx)
	var rows []cacheEntry
	if err := c.db.WithContext(ctx).Table(c.table).Where("cache_key = ?", key).Limit(1).Find(&rows).Error; err != nil {
		return ReadResult{Status: ReadUnavailable, Err: fmt.Errorf("cache: database get: %w", err)}
	}
	if len(rows) == 0 {
		return ReadResult{Status: ReadMiss}
	}
	row := rows[0]
	now := time.Now()
	if row.ExpiresAt != nil && !row.ExpiresAt.After(now) {
		// Best-effort lazy expiry cleanup; the entry is a miss either way.
		_ = c.db.WithContext(ctx).Table(c.table).
			Where("cache_key = ? AND expires_at IS NOT NULL AND expires_at <= ?", key, now).
			Delete(&cacheEntry{}).Error
		return ReadResult{Status: ReadMiss}
	}
	v, err := decode(row.Payload)
	if err != nil {
		// Drop undecodable payloads so Has does not report true forever for a
		// key Get can never return.
		_ = c.db.WithContext(ctx).Table(c.table).Where("cache_key = ?", key).Delete(&cacheEntry{}).Error
		return ReadResult{Status: ReadCorrupt, Err: fmt.Errorf("cache: database decode: %w", err)}
	}
	return ReadResult{Status: ReadHit, Value: v}
}

func (c *databaseCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if err := c.checkTable(); err != nil {
		return err
	}
	ctx = normalizeCtx(ctx)
	ttl = c.normalizeTTL(ttl)
	payload, err := encode(value)
	if err != nil {
		return err
	}
	entry := cacheEntry{Key: key, Payload: payload, ExpiresAt: expiryAt(time.Now(), ttl)}
	err = c.db.WithContext(ctx).Table(c.table).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "cache_key"}},
		DoUpdates: clause.Assignments(map[string]any{"payload": payload, "expires_at": entry.ExpiresAt}),
	}).Create(&entry).Error
	if err != nil {
		return fmt.Errorf("cache: database set: %w", err)
	}
	c.sweep(ctx)
	return nil
}

func (c *databaseCache) Delete(ctx context.Context, key string) error {
	if err := c.checkTable(); err != nil {
		return err
	}
	ctx = normalizeCtx(ctx)
	if err := c.db.WithContext(ctx).Table(c.table).Where("cache_key = ?", key).Delete(&cacheEntry{}).Error; err != nil {
		return fmt.Errorf("cache: database delete: %w", err)
	}
	return nil
}

func (c *databaseCache) Has(ctx context.Context, key string) bool {
	ok, _ := c.HasWithError(ctx, key)
	return ok
}

func (c *databaseCache) HasResult(ctx context.Context, key string) (bool, error) {
	return c.HasWithError(ctx, key)
}

func (c *databaseCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if err := c.checkTable(); err != nil {
		return false, err
	}
	ctx = normalizeCtx(ctx)
	now := time.Now()
	var n int64
	err := c.db.WithContext(ctx).Table(c.table).
		Where("cache_key = ? AND (expires_at IS NULL OR expires_at > ?)", key, now).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("cache: database has: %w", err)
	}
	return n > 0, nil
}

func (c *databaseCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	v, ok, _ := c.GetAndDeleteWithError(ctx, key)
	return v, ok
}

func (c *databaseCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	r := c.GetAndDeleteResult(ctx, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

func (c *databaseCache) GetAndDeleteResult(ctx context.Context, key string) ReadResult {
	if err := c.checkTable(); err != nil {
		return ReadResult{Status: ReadUnavailable, Err: err}
	}
	ctx = normalizeCtx(ctx)
	for range 2 {
		var rows []cacheEntry
		if err := c.db.WithContext(ctx).Table(c.table).Where("cache_key = ?", key).Limit(1).Find(&rows).Error; err != nil {
			return ReadResult{Status: ReadUnavailable, Err: fmt.Errorf("cache: database get-and-delete: %w", err)}
		}
		if len(rows) == 0 {
			return ReadResult{Status: ReadMiss}
		}
		row := rows[0]
		now := time.Now()
		if row.ExpiresAt != nil && !row.ExpiresAt.After(now) {
			_ = c.db.WithContext(ctx).Table(c.table).
				Where("cache_key = ? AND expires_at IS NOT NULL AND expires_at <= ?", key, now).
				Delete(&cacheEntry{}).Error
			return ReadResult{Status: ReadMiss}
		}
		res := c.db.WithContext(ctx).Table(c.table).
			Where("cache_key = ? AND payload = ? AND (expires_at IS NULL OR expires_at > ?)", key, row.Payload, now).
			Delete(&cacheEntry{})
		if res.Error != nil {
			return ReadResult{Status: ReadUnavailable, Err: fmt.Errorf("cache: database get-and-delete: %w", res.Error)}
		}
		if res.RowsAffected > 0 {
			// Consume first (like Redis GETDEL), then decode: corrupt payloads
			// are removed rather than left Has=true forever.
			v, err := decode(row.Payload)
			if err != nil {
				return ReadResult{Status: ReadCorrupt, Err: fmt.Errorf("cache: database decode: %w", err)}
			}
			return ReadResult{Status: ReadHit, Value: v}
		}
		// Another writer changed the row between read and delete; retry the
		// read so we do not consume a newer value we never observed.
	}
	return ReadResult{Status: ReadMiss}
}

func (c *databaseCache) DeleteByPrefix(ctx context.Context, prefix string) error {
	if err := c.checkTable(); err != nil {
		return err
	}
	ctx = normalizeCtx(ctx)
	// substr() is portable across sqlite/mysql/postgres and avoids LIKE
	// wildcard escaping differences (prefix may contain % or _).
	if err := c.db.WithContext(ctx).Table(c.table).
		Where("substr(cache_key, 1, ?) = ?", utf8.RuneCountInString(prefix), prefix).
		Delete(&cacheEntry{}).Error; err != nil {
		return fmt.Errorf("cache: database DeleteByPrefix: %w", err)
	}
	return nil
}

func (c *databaseCache) Clear(ctx context.Context) error {
	if err := c.checkTable(); err != nil {
		return err
	}
	ctx = normalizeCtx(ctx)
	q := c.db.WithContext(ctx).Table(c.table)
	for _, prefix := range ReservedKeyPrefixes() {
		// Keep framework runtime state (locks/session/refresh/permission/
		// captcha/notification/rate-limit namespaces) during Clear.
		q = q.Where("substr(cache_key, 1, ?) <> ?", utf8.RuneCountInString(prefix), prefix)
	}
	if err := q.Delete(&cacheEntry{}).Error; err != nil {
		return fmt.Errorf("cache: database Clear: %w", err)
	}
	return nil
}

// --- atomic lock capability (AtomicLockStore) ------------------------------

func (c *databaseCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if err := c.checkTable(); err != nil {
		return false, err
	}
	ctx = normalizeCtx(ctx)
	ttl = c.normalizeTTL(ttl)
	payload, err := encode(value)
	if err != nil {
		return false, err
	}
	now := time.Now()
	entry := cacheEntry{Key: key, Payload: payload, ExpiresAt: expiryAt(now, ttl)}
	res := c.db.WithContext(ctx).Table(c.table).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "cache_key"}},
		DoNothing: true,
	}).Create(&entry)
	if res.Error != nil {
		return false, fmt.Errorf("cache: database SetNX: %w", res.Error)
	}
	// MySQL ON DUPLICATE KEY UPDATE may report an affected row for an unchanged
	// existing row when clientFoundRows=true. Verify ownership by reading back
	// the stored payload instead of trusting RowsAffected alone.
	if res.RowsAffected > 0 {
		if held, verr := c.setNXHeld(ctx, key, payload); verr != nil {
			return false, fmt.Errorf("cache: database SetNX verify: %w", verr)
		} else if held {
			c.sweep(ctx)
			return true, nil
		}
	}
	now = time.Now()
	upd := c.db.WithContext(ctx).Table(c.table).
		Where("cache_key = ? AND expires_at IS NOT NULL AND expires_at <= ?", key, now).
		Updates(map[string]any{"payload": payload, "expires_at": expiryAt(now, ttl)})
	if upd.Error != nil {
		return false, fmt.Errorf("cache: database SetNX takeover: %w", upd.Error)
	}
	if upd.RowsAffected <= 0 {
		return false, nil
	}
	held, err := c.setNXHeld(ctx, key, payload)
	if err != nil {
		return false, fmt.Errorf("cache: database SetNX takeover verify: %w", err)
	}
	return held, nil
}

func (c *databaseCache) setNXHeld(ctx context.Context, key string, payload []byte) (bool, error) {
	var rows []cacheEntry
	now := time.Now()
	err := c.db.WithContext(ctx).Table(c.table).
		Where("cache_key = ? AND (expires_at IS NULL OR expires_at > ?)", key, now).
		Limit(1).Find(&rows).Error
	if err != nil {
		return false, err
	}
	return len(rows) == 1 && bytes.Equal(rows[0].Payload, payload), nil
}

func (c *databaseCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if err := c.checkTable(); err != nil {
		return false, err
	}
	ctx = normalizeCtx(ctx)
	payload, err := encode(value)
	if err != nil {
		return false, err
	}
	now := time.Now()
	res := c.db.WithContext(ctx).Table(c.table).
		Where("cache_key = ? AND payload = ? AND (expires_at IS NULL OR expires_at > ?)", key, payload, now).
		Delete(&cacheEntry{})
	if res.Error != nil {
		return false, fmt.Errorf("cache: database CompareAndDelete: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

func (c *databaseCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if err := c.checkTable(); err != nil {
		return false, err
	}
	ctx = normalizeCtx(ctx)
	ttl = c.normalizeTTL(ttl)
	payload, err := encode(value)
	if err != nil {
		return false, err
	}
	now := time.Now()
	match := "cache_key = ? AND payload = ? AND (expires_at IS NULL OR expires_at > ?)"
	res := c.db.WithContext(ctx).Table(c.table).
		Where(match, key, payload, now).
		Updates(map[string]any{"expires_at": expiryAt(now, ttl)})
	if res.Error != nil {
		return false, fmt.Errorf("cache: database CompareAndRenew: %w", res.Error)
	}
	if res.RowsAffected > 0 {
		return true, nil
	}
	// MySQL reports changed rows (not matched rows) by default; a renew to the
	// same expiry value (e.g. ttl=0 / no expiry => NULL -> NULL, or same ms)
	// reports 0 even though the owner still holds an unexpired lock. Verify.
	var n int64
	if err := c.db.WithContext(ctx).Table(c.table).Where(match, key, payload, now).Count(&n).Error; err != nil {
		return false, fmt.Errorf("cache: database CompareAndRenew verify: %w", err)
	}
	return n > 0, nil
}

// databaseDriver uses the framework database connection injected through
// Deps.DB (bootstrap passes app.DB() via NewWithDeps).
func (*databaseCache) distributedLockStore() {}

type databaseDriver struct{}

func (databaseDriver) Name() string { return "database" }
func (databaseDriver) Open(_ config.CacheConfig, _ *goredis.Client) (CacheInterface, error) {
	return nil, errors.New("cache: database driver requires a database connection (use cache.NewWithDeps)")
}

func (databaseDriver) OpenWithDeps(cfg config.CacheConfig, deps Deps) (CacheInterface, error) {
	return newDatabaseCache(cfg, deps.DB, deps.Env)
}
