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

type testItem struct {
	owner   string
	expires time.Time
}

type testStore struct {
	mu    sync.Mutex
	now   time.Time
	items map[string]testItem

	setNXHook func(context.Context, string, string, time.Duration) (bool, error)
	renewHook func(context.Context, string, string, time.Duration) (bool, error)
	delHook   func(context.Context, string, string) (bool, error)
}

func newTestStore() *testStore {
	return &testStore{
		now:   time.Unix(1000, 0),
		items: make(map[string]testItem),
	}
}

func (s *testStore) advance(d time.Duration) {
	s.mu.Lock()
	s.now = s.now.Add(d)
	s.mu.Unlock()
}

func (s *testStore) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if s.setNXHook != nil {
		return s.setNXHook(ctx, key, value, ttl)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if it, ok := s.items[key]; ok && it.expires.After(s.now) {
		return false, nil
	}
	s.items[key] = testItem{owner: value, expires: s.now.Add(ttl)}
	return true, nil
}

func (s *testStore) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if s.renewHook != nil {
		return s.renewHook(ctx, key, value, ttl)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[key]
	if !ok || !it.expires.After(s.now) || it.owner != value {
		return false, nil
	}
	it.expires = s.now.Add(ttl)
	s.items[key] = it
	return true, nil
}

func (s *testStore) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if s.delHook != nil {
		return s.delHook(ctx, key, value)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[key]
	if !ok || !it.expires.After(s.now) || it.owner != value {
		return false, nil
	}
	delete(s.items, key)
	return true, nil
}

func TestLeaseLifecycleAndOwnerGuard(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	l1 := lease.New(store, "k", time.Second)
	if ok, err := l1.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire = %v, %v", ok, err)
	}
	if l1.Token() == "" || l1.FencingToken() == 0 || !l1.Held() {
		t.Fatalf("lease state token=%q fence=%d held=%v", l1.Token(), l1.FencingToken(), l1.Held())
	}
	if ok, err := l1.Acquire(ctx); err != nil || ok {
		t.Fatalf("re-Acquire = %v, %v; want false,nil", ok, err)
	}
	l2 := lease.New(store, "k", time.Second)
	if ok, err := l2.Acquire(ctx); err != nil || ok {
		t.Fatalf("second Acquire = %v, %v; want false,nil", ok, err)
	}
	if ok, err := l1.Renew(ctx); err != nil || !ok {
		t.Fatalf("Renew = %v, %v", ok, err)
	}
	if ok, err := l1.Release(ctx); err != nil || !ok {
		t.Fatalf("Release = %v, %v", ok, err)
	}
	if l1.Held() {
		t.Fatal("released lease still reports Held")
	}
	if ok, err := l2.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire after release = %v, %v", ok, err)
	}

	// Expiry + takeover: stale owner cannot renew or delete the new owner.
	store.advance(2 * time.Second)
	l3 := lease.New(store, "takeover", 100*time.Millisecond)
	if ok, err := l3.Acquire(ctx); err != nil || !ok {
		t.Fatalf("l3 Acquire = %v, %v", ok, err)
	}
	store.advance(150 * time.Millisecond)
	l4 := lease.New(store, "takeover", time.Second)
	if ok, err := l4.Acquire(ctx); err != nil || !ok {
		t.Fatalf("l4 Acquire after expiry = %v, %v", ok, err)
	}
	if ok, err := l3.Renew(ctx); err != nil || ok {
		t.Fatalf("stale Renew = %v, %v; want false,nil", ok, err)
	}
	if !l3.Lost() {
		t.Fatal("stale lease was not marked lost")
	}
	if ok, err := l3.Release(ctx); err != nil || ok {
		t.Fatalf("stale Release = %v, %v; want false,nil", ok, err)
	}
	if ok, err := l4.Renew(ctx); err != nil || !ok {
		t.Fatalf("new owner Renew after stale Release = %v, %v", ok, err)
	}
}

func TestLeaseFencingTokensIncreaseAndRejectRegression(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	var seq atomic.Uint64
	fencer := lease.FencerFunc(func(context.Context, string) (uint64, error) {
		return seq.Add(1), nil
	})
	l := lease.New(store, "fence", time.Second, lease.WithFencer(fencer))
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire 1 = %v, %v", ok, err)
	}
	t1 := l.FencingToken()
	if t1 != 1 || l.CheckFencing(t1) != nil {
		t.Fatalf("first fencing token = %d, check=%v", t1, l.CheckFencing(t1))
	}
	if _, err := l.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.CheckFencing(t1); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("released lease CheckFencing = %v, want ErrLost", err)
	}
	if ok, err := l.Acquire(ctx); err != nil || !ok {
		t.Fatalf("Acquire 2 = %v, %v", ok, err)
	}
	t2 := l.FencingToken()
	if t2 <= t1 {
		t.Fatalf("fencing token did not increase: %d then %d", t1, t2)
	}
	if err := l.CheckFencing(t1); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("old fencing token accepted: %v", err)
	}
	l.MarkLost()
	if err := l.CheckFencing(t2); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("lost lease accepted fencing token: %v", err)
	}

	// A regressing fencer is rejected and does not leave the key held.
	var calls atomic.Int32
	bad := lease.New(store, "bad-fence", time.Second, lease.WithFencer(lease.FencerFunc(func(context.Context, string) (uint64, error) {
		if calls.Add(1) == 1 {
			return 5, nil
		}
		return 5, nil
	})))
	if ok, err := bad.Acquire(ctx); err != nil || !ok {
		t.Fatalf("bad lease Acquire 1 = %v, %v", ok, err)
	}
	if _, err := bad.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := bad.Acquire(ctx); err == nil || ok || !errors.Is(err, lease.ErrInvalid) {
		t.Fatalf("regressing fencer Acquire = %v, %v; want ErrInvalid", ok, err)
	}
	if bad.Held() {
		t.Fatal("failed fencer left lease held")
	}
	if ok, _ := lease.New(store, "bad-fence", time.Second).Acquire(ctx); !ok {
		t.Fatal("failed fencer did not roll back backend key")
	}
}

func TestLeaseDoSuccessAndErrorPropagation(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	l := lease.New(store, "do", 200*time.Millisecond)
	ran := false
	if err := l.Do(ctx, func(runCtx context.Context) error {
		ran = true
		if runCtx.Err() != nil {
			return runCtx.Err()
		}
		return nil
	}); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if !ran {
		t.Fatal("Do did not run fn")
	}
	probe := lease.New(store, "do", time.Second)
	if ok, err := probe.Acquire(ctx); err != nil || !ok {
		t.Fatalf("lease not released after Do: %v %v", ok, err)
	}
	_, _ = probe.Release(ctx)

	sentinel := errors.New("job failed")
	if err := l.Do(ctx, func(context.Context) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("Do fn error = %v, want sentinel", err)
	}
	if ok, _ := probe.Acquire(ctx); !ok {
		t.Fatal("lease not released after fn error")
	}
	_, _ = probe.Release(ctx)

	// Release losing ownership makes a successful fn return ErrLost.
	store.delHook = func(context.Context, string, string) (bool, error) { return false, nil }
	if err := l.Do(ctx, func(context.Context) error { return nil }); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("Do release lost = %v, want ErrLost", err)
	}
	store.delHook = nil
}

func TestLeaseDoLostCancelsContext(t *testing.T) {
	ctx := context.Background()
	store := newTestStore()
	store.renewHook = func(context.Context, string, string, time.Duration) (bool, error) {
		return false, nil
	}
	l := lease.New(store, "lost-do", 500*time.Millisecond)
	canceled := make(chan struct{})
	err := l.Do(ctx, func(runCtx context.Context) error {
		<-runCtx.Done()
		close(canceled)
		return runCtx.Err()
	})
	if !errors.Is(err, lease.ErrLost) {
		t.Fatalf("Do lost error = %v, want ErrLost", err)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("critical-section context was not canceled on lease loss")
	}
	if l.Held() {
		t.Fatal("lost lease still reported held after Do cleanup")
	}
}
