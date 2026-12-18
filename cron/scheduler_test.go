package cron

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

func newRedisCache(t *testing.T) (cache.CacheInterface, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	return c, mr
}

func TestAdd(t *testing.T) {
	store, _ := newRedisCache(t)
	s := New(config.CronConfig{Enabled: true}, zap.NewNop(), store)

	if err := s.Add("not a cron spec", "bad", func(context.Context) error { return nil }); err == nil {
		t.Fatal("invalid spec should error")
	}
	// A malformed timezone prefix panics inside robfig's parser; Add must turn
	// it into an error instead of crashing the process.
	if err := s.Add("TZ=UTC", "tz", func(context.Context) error { return nil }); err == nil {
		t.Fatal("malformed TZ spec should error")
	}
	if err := s.Add("* * * * *", "nil", nil); err == nil {
		t.Fatal("nil job should error")
	}

	ran := make(chan struct{}, 1)
	if err := s.Add("@every 1s", "ping", func(context.Context) error {
		select {
		case ran <- struct{}{}:
		default:
		}
		return nil
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Add("* * * * *", "ping", func(context.Context) error { return nil }); err == nil {
		t.Fatal("duplicate job name should error")
	}
	if err := s.Add("*/5 * * * * *", "seconds", func(context.Context) error { return nil }); err != nil {
		t.Fatalf("6-field spec should be accepted: %v", err)
	}

	s.Start()
	defer s.Stop()
	select {
	case <-ran:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not run")
	}
}

func TestStopCancelsJobContext(t *testing.T) {
	store, _ := newRedisCache(t)
	s := New(config.CronConfig{Enabled: true}, zap.NewNop(), store)
	started := make(chan struct{})
	canceled := make(chan struct{})
	var once sync.Once
	if err := s.Add("* * * * * *", "waiter", func(ctx context.Context) error {
		once.Do(func() { close(started) })
		<-ctx.Done()
		close(canceled)
		return ctx.Err()
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	s.Start()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		s.Stop()
		t.Fatal("job did not start")
	}
	done := make(chan struct{})
	go func() { s.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop blocked despite cooperative job context cancellation")
	}
	select {
	case <-canceled:
	default:
		t.Fatal("job context was not cancelled by Stop")
	}
}

func TestStopDrainsCooperativeJobAndReleasesLease(t *testing.T) {
	base := newCronMemoryCache(t)
	var deletes atomic.Int32
	store := &hookedCronCache{
		CacheInterface: base,
		del: func(ctx context.Context, key, value string) (bool, error) {
			deletes.Add(1)
			return base.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
		},
	}
	s := New(config.CronConfig{Enabled: true, LockTTL: 5}, zap.NewNop(), store)
	started := make(chan struct{})
	finished := make(chan struct{})
	runDone := make(chan struct{})
	go func() {
		s.run("cooperative-job", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			time.Sleep(40 * time.Millisecond)
			close(finished)
			return nil
		}, jobOptions{})
		close(runDone)
	}()
	<-started

	s.Stop()
	select {
	case <-finished:
	default:
		t.Fatal("Stop returned before cooperative job drained")
	}
	select {
	case <-runDone:
	case <-time.After(time.Second):
		t.Fatal("cooperative job did not finish after Stop")
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
	if s.hasLeases() {
		t.Fatal("lease entry left behind after cooperative drain")
	}
}

func TestDisabled(t *testing.T) {
	store, _ := newRedisCache(t)
	s := New(config.CronConfig{Enabled: false}, zap.NewNop(), store)
	ran := make(chan struct{}, 1)
	if err := s.Add("@every 1s", "job", func(context.Context) error {
		ran <- struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	s.Start()
	if s.Running() {
		t.Fatal("disabled scheduler should not run")
	}
	select {
	case <-ran:
		t.Fatal("disabled scheduler ran a job")
	case <-time.After(200 * time.Millisecond):
	}
	s.Stop()
}

func TestLock(t *testing.T) {
	store, _ := newRedisCache(t)
	cfg := config.CronConfig{Enabled: true, LockTTL: 5}
	s1 := New(cfg, zap.NewNop(), store)
	s2 := New(cfg, zap.NewNop(), store)
	defer s1.Stop()
	defer s2.Stop()

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		s1.run("job", func(context.Context) error {
			close(started)
			<-release
			return nil
		}, jobOptions{})
		close(done)
	}()
	<-started

	var secondRuns atomic.Int32
	s2.run("job", func(context.Context) error {
		secondRuns.Add(1)
		return nil
	}, jobOptions{})
	if secondRuns.Load() != 0 {
		t.Fatal("second scheduler ran while the lock was held")
	}

	close(release)
	<-done

	// Leader lease is held across runs: after the first short job finishes, a
	// skewed second scheduler must still not run the same scheduled job.
	s2.run("job", func(context.Context) error {
		secondRuns.Add(1)
		return nil
	}, jobOptions{})
	if secondRuns.Load() != 0 {
		t.Fatalf("second scheduler ran the same job after leader finished: %d", secondRuns.Load())
	}

	// Releasing the leader (graceful Stop) lets the second instance take over.
	s1.Stop()
	s2.run("job", func(context.Context) error {
		secondRuns.Add(1)
		return nil
	}, jobOptions{})
	if secondRuns.Load() != 1 {
		t.Fatalf("second scheduler did not run after leader stop: %d", secondRuns.Load())
	}
}

func TestRenew(t *testing.T) {
	ctx := context.Background()
	store, mr := newRedisCache(t)
	ls, ok := store.(cache.AtomicLockStore)
	if !ok {
		t.Fatal("built-in cache must implement AtomicLockStore")
	}

	// Owner-guarded renewal: only the owner token can extend the lock.
	if acquired, err := ls.SetNX(ctx, "test:renew", "owner-1", 200*time.Millisecond); err != nil || !acquired {
		t.Fatalf("SetNX = %v, %v", acquired, err)
	}
	if renewed, _ := ls.CompareAndRenew(ctx, "test:renew", "owner-2", 200*time.Millisecond); renewed {
		t.Fatal("wrong owner renewed the lock")
	}
	// miniredis TTL only advances via FastForward (it has a virtual clock).
	mr.FastForward(120 * time.Millisecond)
	if renewed, _ := ls.CompareAndRenew(ctx, "test:renew", "owner-1", 200*time.Millisecond); !renewed {
		t.Fatal("owner renew failed")
	}
	// Past the original TTL, still held because renew extended it.
	mr.FastForward(120 * time.Millisecond)
	if acquired, _ := ls.SetNX(ctx, "test:renew", "owner-3", time.Second); acquired {
		t.Fatal("lock was not extended by renew")
	}
	// Let the renewed TTL lapse → free again.
	mr.FastForward(150 * time.Millisecond)
	if acquired, _ := ls.SetNX(ctx, "test:renew", "owner-4", time.Second); !acquired {
		t.Fatal("lock should expire after renewed TTL")
	}

	// Scheduler auto-renew keeps a long-running job's lock past lock_ttl:
	// advance the virtual clock past the original TTL but within the window
	// the real-time renewer keeps extending.
	s1 := New(config.CronConfig{Enabled: true, LockTTL: 1}, zap.NewNop(), store)
	s2 := New(config.CronConfig{Enabled: true, LockTTL: 1}, zap.NewNop(), store)
	defer s1.Stop()
	defer s2.Stop()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		s1.run("long", func(context.Context) error {
			close(started)
			<-release
			return nil
		}, jobOptions{})
		close(done)
	}()
	<-started
	mr.FastForward(800 * time.Millisecond)
	// Wait (bounded) for the real-time renewer to refresh the TTL; miniredis's
	// virtual clock only advances via FastForward.
	// The redis cache namespaces keys with "axon:cache:" (cache.redisKeyPrefix).
	key := "axon:cache:axon:lock:" + lockKeyPrefix + "long"
	deadline := time.Now().Add(3 * time.Second)
	for mr.TTL(key) <= 500*time.Millisecond {
		if time.Now().After(deadline) {
			t.Fatalf("lock TTL was not renewed (ttl=%v)", mr.TTL(key))
		}
		time.Sleep(10 * time.Millisecond)
	}
	mr.FastForward(500 * time.Millisecond) // effective time 1.3s: past original TTL, within renewed
	var ran atomic.Int32
	s2.run("long", func(context.Context) error { ran.Add(1); return nil }, jobOptions{})
	if ran.Load() != 0 {
		t.Fatal("lock expired during a long-running job (auto-renew failed)")
	}
	close(release)
	<-done
}

func TestRelease(t *testing.T) {
	ctx := context.Background()
	store, _ := newRedisCache(t)
	cfg := config.CronConfig{Enabled: true, LockTTL: 5}
	s := New(cfg, zap.NewNop(), store)
	ls, ok := store.(cache.AtomicLockStore)
	if !ok {
		t.Fatal("built-in cache must implement AtomicLockStore")
	}

	// Owner-guarded delete: another owner cannot remove the lock.
	if acquired, err := ls.SetNX(ctx, "test:release", "owner-a", time.Second); err != nil || !acquired {
		t.Fatalf("SetNX = %v, %v", acquired, err)
	}
	if deleted, _ := ls.CompareAndDelete(ctx, "test:release", "owner-b"); deleted {
		t.Fatal("wrong owner deleted the lock")
	}
	if acquired, _ := ls.SetNX(ctx, "test:release", "owner-c", time.Second); acquired {
		t.Fatal("lock was removed by the wrong owner")
	}
	if deleted, _ := ls.CompareAndDelete(ctx, "test:release", "owner-a"); !deleted {
		t.Fatal("owner release failed")
	}

	// The leader lease stays held across runs (preventing skewed duplicate
	// ticks) and is released on graceful Stop, including after a panic.
	s.run("release-ok", func(context.Context) error { return nil }, jobOptions{})
	s2 := New(cfg, zap.NewNop(), store)
	defer s2.Stop()
	var ran atomic.Int32
	s2.run("release-ok", func(context.Context) error { ran.Add(1); return nil }, jobOptions{})
	if ran.Load() != 0 {
		t.Fatal("second scheduler acquired leader lease before first stopped")
	}
	s.Stop()
	s2.run("release-ok", func(context.Context) error { ran.Add(1); return nil }, jobOptions{})
	if ran.Load() != 1 {
		t.Fatalf("leader lease not released by Stop: ran=%d", ran.Load())
	}
	s.run("release-panic", func(context.Context) error { panic("boom") }, jobOptions{})
	s.Stop()
	s2.run("release-panic", func(context.Context) error { ran.Add(1); return nil }, jobOptions{})
	if ran.Load() != 2 {
		t.Fatalf("leader lease stuck after panicking job: ran=%d", ran.Load())
	}
}

func TestPanicRecover(t *testing.T) {
	ctx := context.Background()

	if err := runJob(ctx, func(context.Context) error { panic("boom") }); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("runJob panic = %v, want error containing boom", err)
	}

	// Scheduler run must recover the panic and continue serving later runs.
	store, _ := newRedisCache(t)
	s := New(config.CronConfig{Enabled: true, LockTTL: 5}, zap.NewNop(), store)
	defer s.Stop()
	s.run("panic-job", func(context.Context) error { panic("boom") }, jobOptions{})

	var ran atomic.Int32
	s.run("after-panic", func(context.Context) error { ran.Add(1); return nil }, jobOptions{})
	if ran.Load() != 1 {
		t.Fatal("scheduler did not survive a job panic")
	}
}
