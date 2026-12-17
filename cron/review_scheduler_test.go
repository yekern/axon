package cron

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

type hookedCronCache struct {
	cache.CacheInterface
	setNX func(context.Context, string, string, time.Duration) (bool, error)
	renew func(context.Context, string, string, time.Duration) (bool, error)
	del   func(context.Context, string, string) (bool, error)
}

func (c *hookedCronCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.setNX != nil {
		return c.setNX(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).SetNX(ctx, key, value, ttl)
}

func (c *hookedCronCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.renew != nil {
		return c.renew(ctx, key, value, ttl)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndRenew(ctx, key, value, ttl)
}

func (c *hookedCronCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if c.del != nil {
		return c.del(ctx, key, value)
	}
	return c.CacheInterface.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
}

func newCronMemoryCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("memory cache: %v", err)
	}
	return c
}

func TestLockTTLZeroStillSkipsOverlappingLocalRun(t *testing.T) {
	s := New(config.CronConfig{Enabled: true, LockTTL: 0}, zap.NewNop(), nil)
	var current, maxSeen, runs atomic.Int32
	if err := s.Add("* * * * * *", "overlap", func(ctx context.Context) error {
		n := current.Add(1)
		for {
			old := maxSeen.Load()
			if n <= old || maxSeen.CompareAndSwap(old, n) {
				break
			}
		}
		runs.Add(1)
		select {
		case <-ctx.Done():
		case <-time.After(1500 * time.Millisecond):
		}
		current.Add(-1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.Start()
	time.Sleep(2300 * time.Millisecond)
	s.Stop()
	if runs.Load() == 0 {
		t.Fatal("job did not run")
	}
	if maxSeen.Load() > 1 {
		t.Fatalf("lock_ttl=0 overlap: max concurrent runs = %d, want 1", maxSeen.Load())
	}
}

func TestConcurrentStopKeepsLeaseUntilJobFinishes(t *testing.T) {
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
	release := make(chan struct{})
	runDone := make(chan struct{})
	go func() {
		s.run("drain-job", func(context.Context) error {
			close(started)
			<-release
			return nil
		}, jobOptions{})
		close(runDone)
	}()
	<-started

	stop1 := make(chan struct{})
	stop2 := make(chan struct{})
	go func() { s.Stop(); close(stop1) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.lifeMu.Lock()
		stopping := s.state == schedulerStopping
		s.lifeMu.Unlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduler did not enter stopping state")
		}
		time.Sleep(time.Millisecond)
	}
	go func() { s.Stop(); close(stop2) }()

	select {
	case <-stop1:
		t.Fatal("first Stop returned before the in-flight job finished")
	case <-stop2:
		t.Fatal("second Stop returned before the in-flight job finished")
	case <-time.After(30 * time.Millisecond):
	}
	if got := deletes.Load(); got != 0 {
		t.Fatalf("lease released before job end: deletes=%d", got)
	}

	close(release)
	<-runDone
	for name, ch := range map[string]chan struct{}{"first": stop1, "second": stop2} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s Stop did not return after drain", name)
		}
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
}

func TestStartDuringStopWaitsAndReleasesOldLease(t *testing.T) {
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
	release := make(chan struct{})
	runDone := make(chan struct{})
	go func() {
		s.run("restart-job", func(context.Context) error {
			close(started)
			<-release
			return nil
		}, jobOptions{})
		close(runDone)
	}()
	<-started

	stopDone := make(chan struct{})
	go func() { s.Stop(); close(stopDone) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.lifeMu.Lock()
		stopping := s.state == schedulerStopping
		s.lifeMu.Unlock()
		if stopping {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduler did not enter stopping state")
		}
		time.Sleep(time.Millisecond)
	}

	startDone := make(chan struct{})
	go func() { s.Start(); close(startDone) }()
	select {
	case <-startDone:
		t.Fatal("Start returned while Stop was still draining")
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	<-runDone
	for name, ch := range map[string]chan struct{}{"stop": stopDone, "start": startDone} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not finish after drain", name)
		}
	}
	if !s.Running() {
		t.Fatal("scheduler should be running after Start during Stop completed")
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("old lease releases = %d, want 1", got)
	}
	s.lifeMu.Lock()
	state := s.state
	s.lifeMu.Unlock()
	if state != schedulerRunning {
		t.Fatalf("state = %v, want running", state)
	}
	if s.hasLeases() {
		t.Fatal("old lease entry left behind after Start during Stop")
	}
	s.Stop()
}

func TestRenewFailureReachesTTLAndSkipsRelease(t *testing.T) {
	base := newCronMemoryCache(t)
	var deletes atomic.Int32
	store := &hookedCronCache{
		CacheInterface: base,
		renew: func(ctx context.Context, _, _ string, _ time.Duration) (bool, error) {
			<-ctx.Done()
			return false, errors.New("renew blocked/failed")
		},
		del: func(ctx context.Context, key, value string) (bool, error) {
			deletes.Add(1)
			return base.(cache.AtomicLockStore).CompareAndDelete(ctx, key, value)
		},
	}
	s := New(config.CronConfig{Enabled: true, LockTTL: 1}, zap.NewNop(), store)
	started := make(chan struct{})
	canceled := make(chan struct{})
	runDone := make(chan struct{})
	start := time.Now()
	go func() {
		s.run("renew-fail", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		}, jobOptions{})
		close(runDone)
	}()
	<-started
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("job context was not canceled after renew failures reached TTL")
	}
	<-runDone
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("renew failure handling took %v, want bounded", elapsed)
	}
	s.leasesMu.Lock()
	lease := s.leases["renew-fail"]
	s.leasesMu.Unlock()
	if lease == nil || !lease.lost.Load() {
		t.Fatal("lease was not marked lost after renew failures reached TTL")
	}
	s.Stop()
	if got := deletes.Load(); got != 0 {
		t.Fatalf("lost lease attempted %d backend releases, want 0", got)
	}
}

func TestSelfStopDoesNotDeadlock(t *testing.T) {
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
	returned := make(chan struct{})
	runDone := make(chan struct{})
	go func() {
		s.run("self-stop", func(context.Context) error {
			s.Stop()
			close(returned)
			return nil
		}, jobOptions{})
		close(runDone)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("synchronous Stop inside a job deadlocked")
	}
	select {
	case <-runDone:
	case <-time.After(2 * time.Second):
		t.Fatal("self-stop job did not finish")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.lifeMu.Lock()
		state := s.state
		s.lifeMu.Unlock()
		if state == schedulerStopped && !s.hasLeases() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("async drain did not finish (state=%v)", state)
		}
		time.Sleep(time.Millisecond)
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("self-stop lease releases = %d, want 1", got)
	}
}

func TestStopReleaseUsesBoundedContext(t *testing.T) {
	base := newCronMemoryCache(t)
	var deletes atomic.Int32
	store := &hookedCronCache{
		CacheInterface: base,
		del: func(ctx context.Context, _, _ string) (bool, error) {
			deletes.Add(1)
			<-ctx.Done()
			return false, ctx.Err()
		},
	}
	s := New(config.CronConfig{Enabled: true, LockTTL: 1}, zap.NewNop(), store)
	s.run("bounded-release", func(context.Context) error { return nil }, jobOptions{})
	start := time.Now()
	s.Stop()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Stop blocked for %v on release backend, want bounded", elapsed)
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("release attempts = %d, want 1", got)
	}
}
