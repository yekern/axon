// Package cache is the unified cache abstraction with swappable backends:
// memory, redis (sharing the go-redis client), ristretto and database
// (cache.md). Each backend lives in its own file (memory.go / redis.go /
// ristretto.go / database.go), mirroring the per-driver layout used by
// filesystem/queue/sms/mail.
package cache

import (
	"context"
	"strings"
	"time"
)

// Framework-owned key namespaces inside the cache key space. Components must
// build their keys from these constants so Clear can protect runtime state.
const (
	KeyPrefixLock            = "axon:lock:"
	KeyPrefixSession         = "session:"
	KeyPrefixSessionLock     = KeyPrefixSession + "lock:"
	KeyPrefixRefresh         = "axon:refresh:"
	KeyPrefixPermission      = "perm:"
	KeyPrefixCaptcha         = "captcha:"
	KeyPrefixCaptchaImage    = KeyPrefixCaptcha + "image:"
	KeyPrefixCaptchaBehavior = KeyPrefixCaptcha + "behavior:"
	KeyPrefixNotification    = "axon:notification:"
	KeyPrefixRateLimit       = "axon:ratelimit:"
)

// reservedKeyPrefixes are preserved by Clear (locks, sessions, refresh tokens,
// permission cache, captcha challenges, notification dedup and rate-limit
// state). Business keys must not reuse these namespaces.
var reservedKeyPrefixes = []string{
	KeyPrefixLock,
	KeyPrefixSession,
	KeyPrefixRefresh,
	KeyPrefixPermission,
	KeyPrefixCaptcha,
	KeyPrefixNotification,
	KeyPrefixRateLimit,
}

// ReservedKeyPrefixes returns a copy of the framework-reserved key prefixes
// that Clear leaves untouched.
func ReservedKeyPrefixes() []string {
	return append([]string(nil), reservedKeyPrefixes...)
}

// IsReservedKey reports whether key belongs to a framework-reserved namespace.
func IsReservedKey(key string) bool {
	for _, prefix := range reservedKeyPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// CacheInterface is the cache contract consumed by business code and framework
// abilities (captcha, session, permission lookup).
type CacheInterface interface {
	Get(ctx context.Context, key string) (any, bool)
	Set(ctx context.Context, key string, value any, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Has(ctx context.Context, key string) bool
	GetAndDelete(ctx context.Context, key string) (any, bool) // atomic consume
	DeleteByPrefix(ctx context.Context, prefix string) error
	Clear(ctx context.Context) error
}

// ErrorAwareCache is the previous-generation optional read capability kept for
// compatibility. Built-in backends now implement ErrorAwareReader (see
// compat.go); old custom drivers and wrappers continue to work through
// Fetch/FetchAndDelete and LegacyCacheAdapter. Old reads map corrupt payloads
// to a miss (found=false, err=nil), preserving T70 behavior.
type ErrorAwareCache interface {
	GetWithError(ctx context.Context, key string) (any, bool, error)
	GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error)
	HasWithError(ctx context.Context, key string) (bool, error)
}

// GetChecked is the legacy (value, found, error) compatibility wrapper around
// Fetch: unavailable becomes err, corrupt/miss become found=false without err.
func GetChecked(ctx context.Context, c CacheInterface, key string) (any, bool, error) {
	r := Fetch(ctx, c, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

// GetAndDeleteChecked is the legacy compatibility wrapper around FetchAndDelete.
func GetAndDeleteChecked(ctx context.Context, c CacheInterface, key string) (any, bool, error) {
	r := FetchAndDelete(ctx, c, key)
	if r.Status == ReadUnavailable {
		return nil, false, r.Err
	}
	return r.Value, r.Status == ReadHit, nil
}

// HasChecked checks key with an error channel when the backend supports it,
// falling back to legacy CacheInterface.Has (miss-only) for old drivers.
func HasChecked(ctx context.Context, c CacheInterface, key string) (bool, error) {
	if c == nil {
		return false, nil
	}
	if r, ok := c.(ErrorAwareReader); ok {
		return r.HasResult(ctx, key)
	}
	if ec, ok := c.(ErrorAwareCache); ok {
		return ec.HasWithError(ctx, key)
	}
	return c.Has(ctx, key), nil
}
