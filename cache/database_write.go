package cache

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"gorm.io/gorm/clause"
)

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
