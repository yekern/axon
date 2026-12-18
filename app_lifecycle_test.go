package axon_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yekern/axon"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

func TestOnCloseRejectedAfterCloseAndFromRunningHook(t *testing.T) {
	old := logger.Snapshot()
	path := filepath.Join(t.TempDir(), "app.log")
	if err := logger.Init(config.LogConfig{
		Level: "warn", Format: "json", Output: "file",
		File: config.LogFileConfig{Path: path, MaxSize: 1, MaxAge: 1, MaxBackups: 1},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	t.Cleanup(func() {
		logger.Sync()
		logger.Restore(old)
	})

	app := axon.NewApplication("lifecycle-reject", "0.0.0")
	var first, nested, late int
	app.OnClose(func() {
		first++
		// The lifecycle is already closed while hooks run, so registering a
		// new hook from inside a hook must be rejected rather than stranded.
		app.OnClose(func() { nested++ })
	})
	app.Close()
	if !app.Closed() {
		t.Fatal("Closed() = false after Close")
	}
	app.OnClose(func() { late++ })
	app.Close()

	if first != 1 || nested != 0 || late != 0 {
		t.Fatalf("hook execution first=%d nested=%d late=%d, want 1/0/0", first, nested, late)
	}
	logger.Sync()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if got := strings.Count(string(data), "rejecting close hook registered after Close"); got != 2 {
		t.Fatalf("rejection log count = %d, want 2 (log=%s)", got, data)
	}
}

func TestConcurrentCloseAndOnCloseNoDuplicateOrStrandedHooks(t *testing.T) {
	const (
		iterations = 50
		hooks      = 16
		closers    = 3
	)
	for it := range iterations {
		app := axon.NewApplication("lifecycle-concurrent", "0.0.0")
		var preRuns atomic.Int32
		app.OnClose(func() { preRuns.Add(1) })

		var total atomic.Int64
		var duplicates atomic.Int32
		perHook := make([]atomic.Int32, hooks)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(hooks + closers)
		for i := range hooks {
			go func() {
				defer wg.Done()
				<-start
				app.OnClose(func() {
					if perHook[i].Add(1) != 1 {
						duplicates.Add(1)
					}
					total.Add(1)
				})
			}()
		}
		for range closers {
			go func() {
				defer wg.Done()
				<-start
				app.Close()
			}()
		}
		close(start)
		wg.Wait()

		if preRuns.Load() != 1 {
			t.Fatalf("iteration %d: pre-registered hook ran %d times, want 1", it, preRuns.Load())
		}
		if duplicates.Load() != 0 {
			t.Fatalf("iteration %d: %d hooks ran more than once", it, duplicates.Load())
		}
		if got := total.Load(); got > hooks {
			t.Fatalf("iteration %d: executed %d hooks, more than registered %d", it, got, hooks)
		}

		// A repeated Close must not run anything left over from the race.
		before := total.Load()
		app.Close()
		if total.Load() != before {
			t.Fatalf("iteration %d: repeated Close ran hooks again", it)
		}
		var late atomic.Bool
		app.OnClose(func() { late.Store(true) })
		app.Close()
		if late.Load() {
			t.Fatalf("iteration %d: hook registered after Close executed", it)
		}
		if !app.Closed() {
			t.Fatalf("iteration %d: Closed() = false", it)
		}
	}
}
