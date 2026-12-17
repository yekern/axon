package cache

import (
	"context"
	"time"
)

// AtomicLockStore is the optional atomic capability a distributed lock needs:
// SET NX acquire, plus owner-checked renew and compare-and-delete release.
//
// The built-in backends implement it — redis via SET NX PX and Lua compare
// scripts, memory and ristretto under their mutex (single-instance only). It
// is deliberately separate from CacheInterface so custom cache drivers are not
// broken; lock consumers (cron, later lock.Lock) type-assert the configured
// backend to this interface.
type AtomicLockStore interface {
	// SetNX stores value under key only when key is absent, with ttl
	// (0 falls back to the backend's default TTL). It reports whether the key
	// was taken.
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	// CompareAndDelete deletes key only when its current value equals value.
	CompareAndDelete(ctx context.Context, key, value string) (bool, error)
	// CompareAndRenew resets key's TTL only when its current value equals
	// value.
	CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// DistributedLockStore marks built-in backends whose AtomicLockStore
// coordinates locks across instances (redis, database). memory/ristretto are
// single-instance only and intentionally do not implement this sealed
// interface, so cron's production lock check inspects the actual assembled
// cache rather than trusting a config string or custom driver override.
type DistributedLockStore interface {
	AtomicLockStore
	distributedLockStore()
}
