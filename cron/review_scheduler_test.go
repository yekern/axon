package cron

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
)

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
