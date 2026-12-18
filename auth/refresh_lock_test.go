package auth

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/lease"
	"github.com/yekern/axon/support"
)

type refreshProbeCache struct {
	cache.CacheInterface
	locks      cache.AtomicLockStore
	renews     atomic.Int32
	failRenew  atomic.Bool
	blockSetNX atomic.Bool
	blockSet   atomic.Bool
}

func newRefreshProbeCache(t *testing.T) *refreshProbeCache {
	t.Helper()
	base, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	locks, ok := base.(cache.AtomicLockStore)
	if !ok {
		t.Fatal("memory cache does not implement AtomicLockStore")
	}
	return &refreshProbeCache{CacheInterface: base, locks: locks}
}

func (c *refreshProbeCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.blockSet.Load() {
		<-ctx.Done()
		return ctx.Err()
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func (c *refreshProbeCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.blockSetNX.Load() {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return c.locks.SetNX(ctx, key, value, ttl)
}

func (c *refreshProbeCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	return c.locks.CompareAndDelete(ctx, key, value)
}

func (c *refreshProbeCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	c.renews.Add(1)
	if c.failRenew.Load() {
		return false, nil
	}
	return c.locks.CompareAndRenew(ctx, key, value, ttl)
}

func newInternalJWT(t *testing.T, c cache.CacheInterface, configure func(*JWTManager)) *JWTManager {
	t.Helper()
	m, err := NewJWTManager("test", config.JWTGuardConfig{
		Secret:     "0123456789abcdef0123456789abcdef",
		Algo:       "HS256",
		Issuer:     "axon",
		Audience:   "app",
		TTL:        "2h",
		RefreshTTL: "720h",
	}, c)
	if err != nil {
		t.Fatalf("NewJWTManager: %v", err)
	}
	if configure != nil {
		configure(m)
	}
	return m
}

func TestRefreshLockKeyReservedAndClearPreserves(t *testing.T) {
	probe := newRefreshProbeCache(t)
	m := newInternalJWT(t, probe, nil)
	key := refreshLockKeyPrefix + m.guard + ":" + encodeComponent("u1")

	if err := m.withUserLock("u1", func(ctx context.Context) error {
		if !cache.IsReservedKey(key) {
			t.Fatalf("refresh lock key %q is not in a reserved cache namespace", key)
		}
		if !probe.Has(ctx, key) {
			t.Fatal("refresh lock key was not acquired")
		}
		if err := probe.Clear(ctx); err != nil {
			return err
		}
		if !probe.Has(ctx, key) {
			t.Fatal("cache.Clear removed the in-flight refresh lock")
		}
		return nil
	}); err != nil {
		t.Fatalf("withUserLock: %v", err)
	}
	if probe.Has(context.Background(), key) {
		t.Fatal("refresh lock key was not released")
	}
}

func TestRefreshLockReleasedWhenCriticalSectionPanics(t *testing.T) {
	probe := newRefreshProbeCache(t)
	m := newInternalJWT(t, probe, nil)
	key := refreshLockKeyPrefix + m.guard + ":" + encodeComponent("u1")
	func() {
		defer func() {
			if got := recover(); got != "boom" {
				t.Fatalf("panic = %v, want boom", got)
			}
		}()
		_ = m.withUserLock("u1", func(ctx context.Context) error {
			if !probe.Has(ctx, key) {
				t.Fatal("refresh lock key was not acquired")
			}
			panic("boom")
		})
		t.Fatal("withUserLock returned normally after panic")
	}()
	if probe.Has(context.Background(), key) {
		t.Fatal("refresh lock key leaked after callback panic")
	}
	if err := m.withUserLock("u1", func(context.Context) error { return nil }); err != nil {
		t.Fatalf("lock after panic recovery: %v", err)
	}
}

func TestRefreshLockRenewsWhileCriticalSectionRuns(t *testing.T) {
	probe := newRefreshProbeCache(t)
	m := newInternalJWT(t, probe, func(m *JWTManager) {
		m.refreshLockTTL = 60 * time.Millisecond
		m.refreshLockOpTimeout = 20 * time.Millisecond
		m.refreshLockWait = 300 * time.Millisecond
	})
	key := refreshLockKeyPrefix + m.guard + ":" + encodeComponent("u1")

	if err := m.withUserLock("u1", func(ctx context.Context) error {
		deadline := time.NewTimer(400 * time.Millisecond)
		defer deadline.Stop()
		for probe.renews.Load() == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-deadline.C:
				return errors.New("lease heartbeat did not renew")
			case <-time.After(5 * time.Millisecond):
			}
		}
		if !probe.Has(ctx, key) {
			t.Fatal("refresh lock expired despite heartbeat renewal")
		}
		return nil
	}); err != nil {
		t.Fatalf("withUserLock: %v", err)
	}
	if probe.Has(context.Background(), key) {
		t.Fatal("refresh lock key was not released")
	}
}

func TestRefreshLockLossCancelsCriticalContext(t *testing.T) {
	probe := newRefreshProbeCache(t)
	probe.failRenew.Store(true)
	m := newInternalJWT(t, probe, func(m *JWTManager) {
		m.refreshLockTTL = 60 * time.Millisecond
		m.refreshLockOpTimeout = 20 * time.Millisecond
		m.refreshLockWait = 300 * time.Millisecond
	})

	err := m.withUserLock("u1", func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
			return errors.New("critical section context was not canceled on lock loss")
		}
	})
	if err == nil || !errors.Is(err, lease.ErrLost) {
		t.Fatalf("withUserLock error = %v, want lease.ErrLost", err)
	}
}

func TestRefreshLockAcquireIsBounded(t *testing.T) {
	probe := newRefreshProbeCache(t)
	probe.blockSetNX.Store(true)
	m := newInternalJWT(t, probe, func(m *JWTManager) {
		m.refreshLockWait = 40 * time.Millisecond
		m.refreshLockOpTimeout = 20 * time.Millisecond
	})
	start := time.Now()
	called := false
	err := m.withUserLock("u1", func(context.Context) error {
		called = true
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "refresh lock timeout") {
		t.Fatalf("withUserLock error = %v, want refresh lock timeout", err)
	}
	if called {
		t.Fatal("critical section ran without acquiring the lock")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("bounded acquire took %v", elapsed)
	}
}

func TestRefreshCacheOperationIsBounded(t *testing.T) {
	probe := newRefreshProbeCache(t)
	probe.blockSet.Store(true)
	m := newInternalJWT(t, probe, func(m *JWTManager) {
		m.refreshLockWait = 300 * time.Millisecond
		m.refreshLockOpTimeout = 30 * time.Millisecond
		m.refreshCacheOpTimeout = 30 * time.Millisecond
	})
	start := time.Now()
	access, refresh, err := m.Sign(&support.Identity{UserID: "u1"})
	if err == nil || !strings.Contains(err.Error(), "store refresh") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Sign error = %v, want bounded store timeout", err)
	}
	if access != "" || refresh != "" {
		t.Fatalf("failed Sign leaked tokens: access=%q refresh=%q", access, refresh)
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("bounded cache operation took %v", elapsed)
	}
}
