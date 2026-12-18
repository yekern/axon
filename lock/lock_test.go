package lock_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/lock"
)

func newMemoryCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("memory cache: %v", err)
	}
	return c
}

func newRedisCache(t *testing.T) (cache.CacheInterface, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatalf("redis cache: %v", err)
	}
	return c, mr
}

// basicCache hides AtomicLockStore to exercise unsupported backends.
type basicCache struct{ cache.CacheInterface }

// typedNilCache implements both interfaces via embedding; a nil *typedNilCache
// stored in cache.CacheInterface is a non-nil interface with a typed-nil value.
type typedNilCache struct {
	cache.CacheInterface
	cache.AtomicLockStore
}

func TestAcquire(t *testing.T) {
	ctx := context.Background()

	backends := map[string]func(t *testing.T) cache.CacheInterface{
		"memory": newMemoryCache,
		"redis":  func(t *testing.T) cache.CacheInterface { c, _ := newRedisCache(t); return c },
		"ristretto": func(t *testing.T) cache.CacheInterface {
			c, err := cache.New(config.CacheConfig{Driver: "ristretto", DefaultTTL: time.Minute}, nil)
			if err != nil {
				t.Fatalf("ristretto cache: %v", err)
			}
			return c
		},
	}
	for name, mk := range backends {
		t.Run(name, func(t *testing.T) {
			c := mk(t)
			l1 := lock.New(c, "acquire-key", time.Minute)
			l2 := lock.New(c, "acquire-key", time.Minute)
			if ok, err := l1.Acquire(ctx); err != nil || !ok {
				t.Fatalf("Acquire = %v, %v; want true", ok, err)
			}
			// Same Lock re-acquiring and a second Lock both fail while held.
			if ok, err := l1.Acquire(ctx); err != nil || ok {
				t.Fatalf("re-Acquire = %v, %v; want false", ok, err)
			}
			if ok, err := l2.Acquire(ctx); err != nil || ok {
				t.Fatalf("second Acquire = %v, %v; want false", ok, err)
			}
			if ok, err := l1.Renew(ctx); err != nil || !ok {
				t.Fatalf("Renew = %v, %v; want true", ok, err)
			}
			if ok, err := l1.Release(ctx); err != nil || !ok {
				t.Fatalf("Release = %v, %v; want true", ok, err)
			}
			if ok, err := l2.Acquire(ctx); err != nil || !ok {
				t.Fatalf("Acquire after release = %v, %v; want true", ok, err)
			}
		})
	}

	// Invalid construction is reported by the operations (New has no error).
	mem := newMemoryCache(t)
	if _, err := lock.New(nil, "x", time.Second).Acquire(ctx); err == nil {
		t.Error("nil cache should error")
	}
	if _, err := lock.New(mem, "", time.Second).Acquire(ctx); err == nil {
		t.Error("empty name should error")
	}
	if _, err := lock.New(mem, "x", 0).Acquire(ctx); err == nil {
		t.Error("non-positive ttl should error")
	}
	if _, err := lock.New(&basicCache{CacheInterface: mem}, "x", time.Second).Acquire(ctx); err == nil {
		t.Error("cache without AtomicLockStore should error")
	}
	var nilLock *lock.Lock
	if _, err := nilLock.Acquire(ctx); err == nil {
		t.Error("nil lock should error")
	}
	var typedNil *typedNilCache
	if _, err := lock.New(typedNil, "x", time.Second).Acquire(ctx); err == nil {
		t.Error("typed-nil cache should error instead of panicking")
	}
}

func TestRenew(t *testing.T) {
	ctx := context.Background()
	c, mr := newRedisCache(t)
	l := lock.New(c, "renew-key", 200*time.Millisecond)
	other := lock.New(c, "renew-key", time.Second)

	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	mr.FastForward(120 * time.Millisecond)
	if ok, err := l.Renew(ctx); err != nil || !ok {
		t.Fatalf("Renew = %v, %v", ok, err)
	}
	// Past the original TTL (200ms), within the renewed window (320ms).
	mr.FastForward(120 * time.Millisecond)
	if ok, _ := other.Acquire(ctx); ok {
		t.Fatal("lock was not extended by Renew")
	}
	// Past the renewed TTL -> free again.
	mr.FastForward(150 * time.Millisecond)
	if ok, _ := other.Acquire(ctx); !ok {
		t.Fatal("lock should expire after renewed TTL")
	}

	// Renew on a lock that was never acquired returns false.
	never := lock.New(c, "not-held", time.Second)
	if ok, err := never.Renew(ctx); err != nil || ok {
		t.Fatalf("Renew(not held) = %v, %v; want false", ok, err)
	}
}

func TestRelease(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	l := lock.New(c, "release-key", time.Second)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("Release = %v, %v; want true", ok, err)
	}
	if ok, err := l.Release(ctx); err != nil || ok {
		t.Fatalf("second Release = %v, %v; want false", ok, err)
	}
	if ok, err := lock.New(c, "release-key", time.Second).Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after release = %v, %v", ok, err)
	}
}

func TestOwnerGuard(t *testing.T) {
	ctx := context.Background()
	c, mr := newRedisCache(t)
	old := lock.New(c, "guard-key", 200*time.Millisecond)
	if ok, err := old.Acquire(ctx); err != nil || !ok {
		t.Fatalf("old Acquire = %v, %v", ok, err)
	}
	// The lock expires and a new owner takes it over.
	mr.FastForward(250 * time.Millisecond)
	owner := lock.New(c, "guard-key", time.Second)
	if ok, err := owner.Acquire(ctx); err != nil || !ok {
		t.Fatalf("new owner Acquire = %v, %v", ok, err)
	}

	// The stale owner can neither renew nor delete the new owner's lock.
	if ok, err := old.Renew(ctx); err != nil || ok {
		t.Fatalf("stale Renew = %v, %v; want false", ok, err)
	}
	if ok, err := old.Release(ctx); err != nil || ok {
		t.Fatalf("stale Release = %v, %v; want false", ok, err)
	}
	// New owner still holds it.
	if ok, err := owner.Renew(ctx); err != nil || !ok {
		t.Fatalf("owner Renew = %v, %v; want true", ok, err)
	}
	third := lock.New(c, "guard-key", time.Second)
	if ok, _ := third.Acquire(ctx); ok {
		t.Fatal("stale owner deleted the new owner's lock")
	}
	if ok, err := owner.Release(ctx); err != nil || !ok {
		t.Fatalf("owner Release = %v, %v", ok, err)
	}
	if ok, err := third.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after owner release = %v, %v", ok, err)
	}
}

func TestAcquireReuseAfterExpiryRotatesOwnership(t *testing.T) {
	ctx := context.Background()
	c, mr := newRedisCache(t)
	l := lock.New(c, "reuse-key", 200*time.Millisecond)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	mr.FastForward(250 * time.Millisecond)
	// Expired remotely while this instance still tracks an active acquisition:
	// a same-instance re-Acquire must not silently take over with the old token.
	if ok, err := l.Acquire(ctx); err != nil || ok {
		t.Fatalf("re-Acquire while locally held = %v, %v; want false", ok, err)
	}
	other := lock.New(c, "reuse-key", time.Second)
	if ok, err := other.Acquire(ctx); err != nil || !ok {
		t.Fatalf("other Acquire = %v, %v", ok, err)
	}
	// Releasing the stale acquisition fails and ends local ownership without
	// touching the new holder's token.
	if ok, err := l.Release(ctx); err != nil || ok {
		t.Fatalf("stale Release = %v, %v; want false", ok, err)
	}
	if ok, err := other.Renew(ctx); err != nil || !ok {
		t.Fatalf("new holder Renew = %v, %v", ok, err)
	}
	_, _ = other.Release(ctx)
	// After Release ended the stale acquisition, the same instance can acquire
	// with a freshly generated owner token.
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after release = %v, %v", ok, err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("Release = %v, %v", ok, err)
	}
}

func TestReleaseErrorClearsLocalStateAndAllowsReacquire(t *testing.T) {
	ctx := context.Background()
	base := newMemoryCache(t)
	sentinel := errors.New("delete backend down")
	var fail atomic.Bool
	fail.Store(true)
	store := &hookedLockCache{
		CacheInterface: base,
		del: func(ctx context.Context, key, value string) (bool, error) {
			if fail.Load() {
				return false, sentinel
			}
			return base.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
		},
	}
	l := lock.New(store, "release-error", time.Second)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	oldFence := l.FencingToken()
	if ok, err := l.Release(ctx); ok || !errors.Is(err, sentinel) {
		t.Fatalf("Release after backend error = %v, %v; want false + sentinel", ok, err)
	}
	if !l.Lost() {
		t.Fatal("Release error did not mark lock lost")
	}
	if err := l.CheckFencing(oldFence); !errors.Is(err, lock.ErrLost) {
		t.Fatalf("old fencing token after Release error = %v, want ErrLost", err)
	}

	// Remote key may still exist; the Lock must retry the backend rather than
	// stay locally held.
	if ok, err := l.Acquire(ctx); err != nil || ok {
		t.Fatalf("Acquire while remote key held = %v, %v; want false,nil", ok, err)
	}

	// Simulate TTL expiry/removal of the remote key, then retry from the same
	// Lock instance after the backend recovers.
	if err := base.Delete(ctx, cache.KeyPrefixLock+"release-error"); err != nil {
		t.Fatalf("delete remote key: %v", err)
	}
	fail.Store(false)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after remote key cleared = %v, %v", ok, err)
	}
	if l.Lost() || l.FencingToken() <= oldFence {
		t.Fatalf("re-acquired lock lost=%v fence=%d (old %d)", l.Lost(), l.FencingToken(), oldFence)
	}
	if err := l.CheckFencing(oldFence); !errors.Is(err, lock.ErrLost) {
		t.Fatalf("old fencing token accepted after re-acquire: %v", err)
	}
	if err := l.CheckFencing(l.FencingToken()); err != nil {
		t.Fatalf("new fencing token rejected: %v", err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("cleanup Release = %v, %v", ok, err)
	}
}

func TestDo(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	l := lock.New(c, "do-key", 500*time.Millisecond)
	probe := lock.New(c, "do-key", time.Second)

	// Success holds the lock during fn and releases afterwards.
	err := l.Do(ctx, func() error {
		if ok, _ := probe.Acquire(ctx); ok {
			return errors.New("probe acquired lock held by Do")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if ok, err := probe.Acquire(ctx); err != nil || !ok {
		t.Fatalf("lock not released after Do: %v %v", ok, err)
	}
	_, _ = probe.Release(ctx)

	// fn error is propagated and the lock is released.
	sentinel := errors.New("job failed")
	if err := l.Do(ctx, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("Do error = %v, want sentinel", err)
	}
	if ok, err := probe.Acquire(ctx); err != nil || !ok {
		t.Fatalf("lock not released after fn error: %v %v", ok, err)
	}
	_, _ = probe.Release(ctx)

	// Contended Do returns ErrNotAcquired without calling fn.
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire: %v %v", ok, err)
	}
	called := false
	err = probe.Do(ctx, func() error {
		called = true
		return nil
	})
	if !errors.Is(err, lock.ErrNotAcquired) || called {
		t.Fatalf("contended Do = %v (called=%v), want ErrNotAcquired", err, called)
	}
	_, _ = l.Release(ctx)

	// A panic inside fn still releases the lock.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic to propagate from Do")
			}
		}()
		_ = l.Do(ctx, func() error { panic("boom") })
	}()
	if ok, err := probe.Acquire(ctx); err != nil || !ok {
		t.Fatalf("lock not released after panic: %v %v", ok, err)
	}
	_, _ = probe.Release(ctx)

	// Nil fn is rejected before acquiring.
	if err := l.Do(ctx, nil); err == nil {
		t.Error("nil func should error")
	}

	// Heartbeat renews the lock while fn outlives ttl (miniredis virtual clock).
	rc, mr := newRedisCache(t)
	hb := lock.New(rc, "do-heartbeat", 300*time.Millisecond)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- hb.Do(ctx, func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	mr.FastForward(200 * time.Millisecond)
	key := "axon:cache:axon:lock:do-heartbeat"
	deadline := time.Now().Add(3 * time.Second)
	for mr.TTL(key) <= 250*time.Millisecond {
		if time.Now().After(deadline) {
			t.Fatalf("heartbeat did not renew lock (ttl=%v)", mr.TTL(key))
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Effective time is now past the original 300ms TTL but within the renewed
	// window; another owner must not acquire it.
	mr.FastForward(200 * time.Millisecond)
	other := lock.New(rc, "do-heartbeat", time.Second)
	if ok, err := other.Acquire(ctx); err != nil || ok {
		t.Fatalf("lock was lost during Do: %v %v", ok, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("heartbeat Do: %v", err)
	}
	if ok, err := other.Acquire(ctx); err != nil || !ok {
		t.Fatalf("heartbeat lock not released after Do: %v %v", ok, err)
	}

	// Canceling the context inside fn must not prevent Release (cleanup uses
	// context.WithoutCancel); redis honors ctx cancellation, so this is
	// observable with the redis backend.
	rc2, _ := newRedisCache(t)
	cl := lock.New(rc2, "do-cancel", 500*time.Millisecond)
	cprobe := lock.New(rc2, "do-cancel", time.Second)
	cctx, cancel := context.WithCancel(ctx)
	if err := cl.Do(cctx, func() error {
		cancel()
		return nil
	}); err != nil {
		t.Fatalf("Do with canceled ctx: %v", err)
	}
	if ok, err := cprobe.Acquire(context.Background()); err != nil || !ok {
		t.Fatalf("lock not released after ctx cancel: %v %v", ok, err)
	}
}
