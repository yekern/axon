package cache

import (
	"context"
	"fmt"
	"time"
)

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
