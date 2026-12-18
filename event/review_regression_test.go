package event

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
	axonlogger "github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue"
)

type captureQueue struct {
	ids []string
}

func (q *captureQueue) Publish(_ context.Context, _ string, msg *queue.Message, _ ...queue.PublishOption) error {
	q.ids = append(q.ids, msg.ID)
	return nil
}
func (q *captureQueue) Consume(context.Context, string, string, queue.Handler, ...queue.ConsumeOption) error {
	return nil
}
func (q *captureQueue) Close() error { return nil }

func TestEmitQueueNilAndUniqueIDs(t *testing.T) {
	d := NewDispatcher(WithQueue(&captureQueue{}, "t"))
	if err := d.EmitQueue(context.Background(), nil); err == nil {
		t.Fatal("EmitQueue(nil) should error")
	}

	cq := &captureQueue{}
	d2 := NewDispatcher(WithQueue(cq, "t"))
	for i := 0; i < 2; i++ {
		if err := d2.EmitQueue(context.Background(), &userCreated{UserID: 42}); err != nil {
			t.Fatal(err)
		}
	}
	if len(cq.ids) != 2 || cq.ids[0] == "" || cq.ids[0] == cq.ids[1] {
		t.Fatalf("emitted IDs = %v, want two distinct non-empty IDs", cq.ids)
	}
}

func TestWorkerPoolCloseBoundedForBlockedHandler(t *testing.T) {
	old := axonlogger.Snapshot()
	logPath := filepath.Join(t.TempDir(), "event.log")
	if err := axonlogger.Init(config.LogConfig{
		Level: "warn", Format: "json", Output: "file",
		File: config.LogFileConfig{Path: logPath, MaxSize: 1, MaxAge: 1, MaxBackups: 1},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	t.Cleanup(func() {
		axonlogger.Sync()
		axonlogger.Restore(old)
	})

	p := newWorkerPool(1)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	if !p.Submit(func() {
		close(started)
		<-release
	}) {
		t.Fatal("first Submit rejected")
	}
	var queuedRan atomic.Bool
	if !p.Submit(func() { queuedRan.Store(true) }) {
		t.Fatal("second Submit rejected")
	}
	<-started

	closeDone := make(chan struct{})
	start := time.Now()
	go func() { p.Close(); close(closeDone) }()
	select {
	case <-closeDone:
	case <-time.After(poolCloseTimeout + 2*time.Second):
		t.Fatal("WorkerPool.Close blocked beyond bounded timeout")
	}
	if elapsed := time.Since(start); elapsed < poolCloseTimeout-500*time.Millisecond {
		t.Fatalf("WorkerPool.Close returned too early (%v)", elapsed)
	}
	if p.Submit(func() {}) {
		t.Fatal("Submit after Close accepted a job")
	}
	if queuedRan.Load() {
		t.Fatal("queued job ran while the only worker was blocked")
	}
	axonlogger.Sync()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read event log: %v", err)
	}
	logText := string(data)
	if !strings.Contains(logText, "worker pool close timed out") {
		t.Fatalf("missing close timeout warning: %s", logText)
	}
	if !strings.Contains(logText, `"unfinished":2`) || !strings.Contains(logText, `"queued":1`) {
		t.Fatalf("close timeout log missing unfinished counts: %s", logText)
	}

	unblock()
	deadline := time.Now().Add(2 * time.Second)
	for !queuedRan.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !queuedRan.Load() {
		t.Fatal("queued job did not drain after blocked handler returned")
	}
	select {
	case <-p.exited:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not exit after blocked handler returned")
	}
	p.Close()
}

func TestEmitAsyncNilDoesNotPanic(t *testing.T) {
	var got error
	d := NewDispatcher(WithPoolSize(1), WithErrorHandler(func(err error) { got = err }))
	defer d.Close()
	d.EmitAsync(context.Background(), nil)
	if got == nil || !strings.Contains(got.Error(), "nil event") {
		t.Fatalf("EmitAsync(nil) error = %v, want nil event", got)
	}
}
