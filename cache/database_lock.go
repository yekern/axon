package cache

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"gorm.io/gorm/clause"
)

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

func (*databaseCache) distributedLockStore() {}
