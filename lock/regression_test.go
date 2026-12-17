package lock_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/lock"
)

type hookedLockCache struct {
	cache.CacheInterface
	setNX func(context.Context, string, string, time.Duration) (bool, error)
	renew func(context.Context, string, string, time.Duration) (bool, error)
	del   func(context.Context, string, string) (bool, error)
}

func (c *hookedLockCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.setNX != nil {
		return c.setNX(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).SetNX(ctx, key, value, ttl)
}

func (c *hookedLockCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.renew != nil {
		return c.renew(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndRenew(ctx, key, value, ttl)
}

func (c *hookedLockCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if c.del != nil {
		return c.del(ctx, key, value)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
}

func TestLockKeysAreNamespacedFromCacheKeys(t *testing.T) {
	c := newMemoryCache(t)
	ctx := context.Background()
	if err := c.Set(ctx, "shared", "business-value", time.Minute); err != nil {
		t.Fatal(err)
	}
	l := lock.New(c, "shared", time.Minute)
	ok, err := l.Acquire(ctx)
	if err != nil || !ok {
		t.Fatalf("lock collided with an ordinary cache key: %v %v", ok, err)
	}
	if err := c.Set(ctx, "shared", "overwritten", time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Renew(ctx); err != nil || !ok {
		t.Fatalf("cache write disturbed lock: %v %v", ok, err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("cache write disturbed lock release: %v %v", ok, err)
	}
}

func TestDoContextCancelsOnRenewLoss(t *testing.T) {
	ctx := context.Background()
	base := newMemoryCache(t)
	var deletes atomic.Int32
	store := &hookedLockCache{
		CacheInterface: base,
		renew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, nil
		},
		del: func(context.Context, string, string) (bool, error) {
			deletes.Add(1)
			return false, nil
		},
	}
	l := lock.New(store, "doctx-loss", 150*time.Millisecond)
	canceled := make(chan struct{})
	err := l.DoContext(ctx, func(fnCtx context.Context) error {
		<-fnCtx.Done()
		close(canceled)
		return fnCtx.Err()
	})
	if !errors.Is(err, lock.ErrLost) {
		t.Fatalf("DoContext error = %v, want ErrLost", err)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("DoContext did not cancel the critical-section context")
	}
	if got := deletes.Load(); got != 0 {
		t.Fatalf("lost lock attempted %d backend releases, want 0", got)
	}
}

func TestDoContextMarksLostAfterRenewErrorsReachTTL(t *testing.T) {
	ctx := context.Background()
	base := newMemoryCache(t)
	var deletes atomic.Int32
	store := &hookedLockCache{
		CacheInterface: base,
		renew: func(context.Context, string, string, time.Duration) (bool, error) {
			return false, errors.New("backend unavailable")
		},
		del: func(context.Context, string, string) (bool, error) {
			deletes.Add(1)
			return false, nil
		},
	}
	l := lock.New(store, "doctx-error-ttl", 120*time.Millisecond)
	start := time.Now()
	err := l.DoContext(ctx, func(fnCtx context.Context) error {
		select {
		case <-fnCtx.Done():
			return fnCtx.Err()
		case <-time.After(3 * time.Second):
			return errors.New("critical section was not canceled")
		}
	})
	if !errors.Is(err, lock.ErrLost) {
		t.Fatalf("DoContext error = %v, want ErrLost", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("lost detection took %v, want bounded near ttl", elapsed)
	}
	if got := deletes.Load(); got != 0 {
		t.Fatalf("lost lock attempted %d backend releases, want 0", got)
	}
}

func TestLockFencingTokenIsAdditiveAndMonotonic(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	l := lock.New(c, "fence-lock", time.Minute)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	first := l.FencingToken()
	if first == 0 || l.CheckFencing(first) != nil {
		t.Fatalf("first fencing token = %d, check=%v", first, l.CheckFencing(first))
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("Release = %v, %v", ok, err)
	}
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("second Acquire = %v, %v", ok, err)
	}
	second := l.FencingToken()
	if second <= first {
		t.Fatalf("fencing token did not increase: %d then %d", first, second)
	}
	if err := l.CheckFencing(first); !errors.Is(err, lock.ErrLost) {
		t.Fatalf("old fencing token accepted: %v", err)
	}
	if err := l.CheckFencing(second); err != nil {
		t.Fatalf("current fencing token rejected: %v", err)
	}
}

func TestRenewAndReleaseUseBoundedContext(t *testing.T) {
	ctx := context.Background()
	base := newMemoryCache(t)
	blockUntilDone := func(c context.Context) error {
		<-c.Done()
		return c.Err()
	}
	store := &hookedLockCache{CacheInterface: base}
	l := lock.New(store, "bounded-ops", 80*time.Millisecond)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	store.renew = func(c context.Context, _, _ string, _ time.Duration) (bool, error) {
		return false, blockUntilDone(c)
	}
	start := time.Now()
	if _, err := l.Renew(ctx); err == nil {
		t.Fatal("blocked Renew should return its context error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Renew blocked for %v, want bounded", elapsed)
	}
	store.del = func(c context.Context, _, _ string) (bool, error) {
		return false, blockUntilDone(c)
	}
	start = time.Now()
	if _, err := l.Release(ctx); err == nil {
		t.Fatal("blocked Release should return its context error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Release blocked for %v, want bounded", elapsed)
	}
}
