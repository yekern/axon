package lease_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/lease"
)

func TestLeaseRenewFailuresReachTTLCancelsSlowHandler(t *testing.T) {
	store := newTestStore()
	store.renewHook = func(context.Context, string, string, time.Duration) (bool, error) {
		return false, errors.New("backend down")
	}
	l := lease.New(store, "ttl-fail", 90*time.Millisecond, lease.WithOpTimeout(20*time.Millisecond))
	start := time.Now()
	err := l.Do(context.Background(), func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, lease.ErrLost) {
		t.Fatalf("Do after renew failures = %v, want ErrLost", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("renew failure handling took %v, want bounded by TTL", elapsed)
	}
	if !l.Lost() {
		t.Fatal("lease not marked lost")
	}
}

func TestLeaseSlowRenewIsBounded(t *testing.T) {
	store := newTestStore()
	store.renewHook = func(ctx context.Context, _, _ string, _ time.Duration) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	}
	// TTL 120ms, per-op bound 15ms: renewal calls must not block past the
	// deadline, and loss must be detected after the full TTL window.
	l := lease.New(store, "slow-renew", 120*time.Millisecond, lease.WithOpTimeout(15*time.Millisecond))
	start := time.Now()
	err := l.Do(context.Background(), func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, lease.ErrLost) {
		t.Fatalf("Do with blocked renew = %v, want ErrLost", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("blocked renew took %v, want bounded", elapsed)
	}
}

func TestLeaseConcurrentAcquireOnlyOneOwner(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	const contenders = 24
	start := make(chan struct{})
	var attempted sync.WaitGroup
	attempted.Add(contenders)
	winners := make(chan *lease.Lease, contenders)
	for range contenders {
		go func() {
			defer attempted.Done()
			<-start
			l := lease.New(store, "contended", time.Second)
			ok, err := l.Acquire(ctx)
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			if ok {
				winners <- l
			}
		}()
	}
	close(start)
	attempted.Wait()
	if got := len(winners); got != 1 {
		t.Fatalf("concurrent winners = %d, want exactly 1", got)
	}
	winner := <-winners
	if _, err := winner.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
}

func TestLeaseDoReleasesOnPanic(t *testing.T) {
	store := newTestStore()
	l := lease.New(store, "panic", 500*time.Millisecond)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_ = l.Do(context.Background(), func(context.Context) error {
			panic("boom")
		})
	}()
	if l.Held() {
		t.Fatal("lease still held after panic")
	}
	if ok, err := lease.New(store, "panic", time.Second).Acquire(context.Background()); err != nil || !ok {
		t.Fatalf("lease not released after panic: %v %v", ok, err)
	}
}

func installToggleDeleteHook(store *testStore, fail *atomic.Bool, sentinel error) {
	store.delHook = func(_ context.Context, key, value string) (bool, error) {
		if fail.Load() {
			return false, sentinel
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		it, ok := store.items[key]
		if !ok || !it.expires.After(store.now) || it.owner != value {
			return false, nil
		}
		delete(store.items, key)
		return true, nil
	}
}

func TestLeaseReleaseErrorClearsLocalStateAndAllowsReacquire(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	sentinel := errors.New("delete backend down")
	var fail atomic.Bool
	fail.Store(true)
	installToggleDeleteHook(store, &fail, sentinel)

	l := lease.New(store, "release-error", time.Second)
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	oldOwner := l.Token()
	oldFence := l.FencingToken()
	if ok, err := l.Release(ctx); ok || !errors.Is(err, sentinel) {
		t.Fatalf("Release after backend error = %v, %v; want false + sentinel", ok, err)
	}
	if l.Held() || l.Token() != "" || !l.Lost() {
		t.Fatalf("Release error left local state held=%v token=%q lost=%v", l.Held(), l.Token(), l.Lost())
	}
	if err := l.CheckFencing(oldFence); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("old fencing token after Release error = %v, want ErrLost", err)
	}

	// The remote key may still exist; the same Lease must retry the backend
	// instead of rejecting itself locally.
	if ok, err := l.Acquire(ctx); err != nil || ok {
		t.Fatalf("Acquire while remote key held = %v, %v; want false,nil", ok, err)
	}

	fail.Store(false)
	if ok, err := store.CompareAndDelete(ctx, "release-error", oldOwner); err != nil || !ok {
		t.Fatalf("cleanup remote key = %v, %v", ok, err)
	}
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after remote key cleared = %v, %v", ok, err)
	}
	if l.Token() == oldOwner || l.Token() == "" || l.FencingToken() <= oldFence || l.Lost() || !l.Held() {
		t.Fatalf("re-acquired lease state owner=%q fence=%d (old %d) held=%v lost=%v",
			l.Token(), l.FencingToken(), oldFence, l.Held(), l.Lost())
	}
	if err := l.CheckFencing(oldFence); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("old fencing token accepted after re-acquire: %v", err)
	}
	if err := l.CheckFencing(l.FencingToken()); err != nil {
		t.Fatalf("new fencing token rejected: %v", err)
	}
	if ok, err := l.Release(ctx); err != nil || !ok {
		t.Fatalf("cleanup Release = %v, %v", ok, err)
	}
}

func TestLeaseDoReleaseErrorEndsAcquisitionAndAllowsRetry(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	sentinel := errors.New("delete backend down")
	var fail atomic.Bool
	fail.Store(true)
	installToggleDeleteHook(store, &fail, sentinel)

	l := lease.New(store, "do-release-error", time.Second)
	ran := false
	if err := l.Do(ctx, func(context.Context) error {
		ran = true
		return nil
	}); !ran || !errors.Is(err, sentinel) {
		t.Fatalf("Do after release error ran=%v err=%v, want true + sentinel", ran, err)
	}
	if l.Held() || !l.Lost() {
		t.Fatalf("Do release error left held=%v lost=%v", l.Held(), l.Lost())
	}

	fail.Store(false)
	store.mu.Lock()
	delete(store.items, "do-release-error")
	store.mu.Unlock()
	ran = false
	if err := l.Do(ctx, func(context.Context) error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("second Do after release error err=%v ran=%v", err, ran)
	}
	if l.Held() {
		t.Fatal("second Do left lease held")
	}
}

func TestHeartbeatMaxFailuresAndHealthyStop(t *testing.T) {
	var attempts atomic.Int32
	lostCh := make(chan error, 1)
	hb := lease.StartHeartbeat(context.Background(), lease.HeartbeatConfig{
		TTL:         time.Minute,
		Interval:    5 * time.Millisecond,
		OpTimeout:   10 * time.Millisecond,
		MaxFailures: 2,
		Renew: func(context.Context) (bool, error) {
			attempts.Add(1)
			return false, errors.New("renew error")
		},
		OnLost: func(err error) { lostCh <- err },
	})
	select {
	case err := <-lostCh:
		if !errors.Is(err, lease.ErrLost) {
			t.Fatalf("heartbeat lost error = %v, want ErrLost", err)
		}
	case <-time.After(time.Second):
		t.Fatal("heartbeat did not report loss at MaxFailures")
	}
	hb.Stop()
	hb.Stop() // idempotent
	if !hb.Lost() || !errors.Is(hb.Err(), lease.ErrLost) {
		t.Fatalf("heartbeat state lost=%v err=%v", hb.Lost(), hb.Err())
	}
	if attempts.Load() < 2 {
		t.Fatalf("renew attempts = %d, want >=2", attempts.Load())
	}

	var healthyRenews atomic.Int32
	healthy := lease.StartHeartbeat(context.Background(), lease.HeartbeatConfig{
		TTL:       time.Second,
		Interval:  5 * time.Millisecond,
		OpTimeout: 20 * time.Millisecond,
		Renew: func(context.Context) (bool, error) {
			healthyRenews.Add(1)
			return true, nil
		},
	})
	time.Sleep(30 * time.Millisecond)
	healthy.Stop()
	if healthy.Lost() || healthy.Err() != nil {
		t.Fatalf("healthy heartbeat marked lost: %v %v", healthy.Lost(), healthy.Err())
	}
	if healthyRenews.Load() == 0 {
		t.Fatal("healthy heartbeat never renewed")
	}
}
