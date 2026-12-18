package event

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type ctxKey struct{}

func TestEmitAsyncDetachesCancellation(t *testing.T) {
	d := NewDispatcher(WithPoolSize(1))
	defer d.Close()
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "kept"))
	cancel()

	done := make(chan struct{})
	d.On("x", func(hctx context.Context, _ Event) error {
		if hctx.Err() != nil {
			t.Errorf("async handler saw canceled context: %v", hctx.Err())
		}
		if got := hctx.Value(ctxKey{}); got != "kept" {
			t.Errorf("async handler lost context value: %v", got)
		}
		close(done)
		return nil
	})
	d.EmitAsync(ctx, &testEvent{name: "x"})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("async handler did not run")
	}
}

func TestDispatcherCloseBoundedForBlockedHandler(t *testing.T) {
	d := NewDispatcher(WithPoolSize(1))
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	d.On("x", func(context.Context, Event) error {
		close(started)
		<-release
		return nil
	})
	d.EmitAsync(context.Background(), &testEvent{name: "x"})
	<-started

	done := make(chan struct{})
	start := time.Now()
	go func() { d.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(poolCloseTimeout + 2*time.Second):
		t.Fatal("Dispatcher.Close blocked beyond bounded timeout")
	}
	if elapsed := time.Since(start); elapsed < poolCloseTimeout-500*time.Millisecond {
		t.Fatalf("Dispatcher.Close returned too early (%v)", elapsed)
	}
	unblock()
}

func TestWithNilErrorHandlerDoesNotPanic(t *testing.T) {
	d := NewDispatcher(WithPoolSize(1), WithErrorHandler(nil))
	d.On("x", func(context.Context, Event) error { return errors.New("boom") })
	d.EmitAsync(context.Background(), &testEvent{name: "x"})
	d.Close()
}

func TestNilEventAndWorkerPoolPanicAreContained(t *testing.T) {
	errCh := make(chan error, 1)
	d := NewDispatcher(WithPoolSize(1), WithErrorHandler(func(err error) { errCh <- err }))
	d.EmitAsync(context.Background(), nil)
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("nil event produced nil error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nil event was not reported to onError")
	}
	d.Close()

	pool := newWorkerPool(1)
	done := make(chan struct{})
	if !pool.Submit(func() { panic("boom") }) {
		t.Fatal("first submit rejected")
	}
	if !pool.Submit(func() { close(done) }) {
		t.Fatal("second submit rejected")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker pool died after a job panic")
	}
	pool.Close()
}
