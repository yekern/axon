package sections

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPersistentSetPrunesExpiredTempWithoutLateTimerEvent(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	s := NewStore(map[string]any{"a": 1})
	s.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	events := make(chan Change, 8)
	cancel, err := s.Watch("a", func(ch Change) { events <- ch })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	defer s.Close()

	if err := s.Set("a", 2, true, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.NewSource != SourceTemp {
			t.Fatalf("first event = %+v, want temp set", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("temp set event not delivered")
	}

	mu.Lock()
	now = now.Add(time.Second)
	mu.Unlock()
	if err := s.Set("a", 3, false, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.OldSource != SourceConfig || ch.NewSource != SourceRuntime || ch.New != 3 {
			t.Fatalf("second event = %+v, want config->runtime", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("persistent set event not delivered")
	}
	select {
	case ch := <-events:
		t.Fatalf("unexpected late event: %+v", ch)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCloseWaitBoundedForSlowWatcherAndLogs(t *testing.T) {
	s := NewStore(map[string]any{"a": 1})
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var calls atomic.Int32
	var logMu sync.Mutex
	var logMsg string
	s.logf = func(format string, args ...any) {
		logMu.Lock()
		logMsg = fmt.Sprintf(format, args...)
		logMu.Unlock()
	}
	if _, err := s.Watch("a", func(Change) {
		calls.Add(1)
		startOnce.Do(func() { close(started) })
		<-release
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("a", 2, false, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("watcher did not start")
	}
	// Queue another pending change; Close must drop it rather than invoke it.
	if err := s.Set("a", 3, false, 0); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.Close()
	elapsed := time.Since(start)
	if elapsed < storeCloseTimeout-200*time.Millisecond || elapsed > storeCloseTimeout+500*time.Millisecond {
		t.Fatalf("Close waited %v, want about %v", elapsed, storeCloseTimeout)
	}
	logMu.Lock()
	msg := logMsg
	logMu.Unlock()
	if !strings.Contains(msg, "close timed out") || !strings.Contains(msg, "1 watcher callback") {
		t.Fatalf("close timeout log = %q", msg)
	}
	close(release)
	select {
	case <-s.notifyDone:
	case <-time.After(time.Second):
		t.Fatal("notify loop did not exit after blocked watcher returned")
	}
	time.Sleep(20 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("watcher calls = %d, want 1 (pending change dropped)", got)
	}
	s.Close()
	if err := s.Set("a", 4, false, 0); err == nil {
		t.Fatal("Set after Close should fail")
	}
}

func TestConcurrentSetCloseLeavesNoNotifyLoop(t *testing.T) {
	s := NewStore(map[string]any{"a": 1})
	var seen atomic.Int32
	if _, err := s.Watch("a", func(Change) { seen.Add(1) }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = s.Set("a", i*100+j, false, 0)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(time.Millisecond)
		s.Close()
	}()
	wg.Wait()
	s.Close()
	if s.notifyDone == nil {
		t.Fatal("watch did not start notify loop")
	}
	select {
	case <-s.notifyDone:
	case <-time.After(time.Second):
		t.Fatal("notify loop left running after Close")
	}
}
