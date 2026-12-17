package queue

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func waitSyncSub(t *testing.T, q *syncQueue, topic string) {
	t.Helper()
	waitSyncSubs(t, q, topic, 1)
}

func waitSyncSubs(t *testing.T, q *syncQueue, topic string, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		q.mu.Lock()
		n := len(q.subs[topic])
		q.mu.Unlock()
		if n >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sync consumers for %q = %d, want %d", topic, n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSync(t *testing.T) {
	q := newSyncQueue()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var calls atomic.Int32
	var got *Message
	go func() {
		done <- q.Consume(ctx, "events", "g", func(_ context.Context, m *Message) error {
			calls.Add(1)
			got = m
			return nil
		})
	}()
	waitSyncSub(t, q, "events")

	// Publish executes the handler synchronously before returning.
	msg := &Message{ID: "1", Body: []byte("x")}
	if err := q.Publish(context.Background(), "events", msg); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if calls.Load() != 1 || got == nil || got.ID != "1" || got.Timestamp.IsZero() {
		t.Fatalf("sync handler calls=%d msg=%+v", calls.Load(), got)
	}

	// Delay is unsupported in sync mode.
	if err := q.Publish(context.Background(), "events", msg, WithDelay(time.Second)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("delay err = %v, want ErrUnsupported", err)
	}
	// No registered consumer for a topic is an explicit publish error.
	if err := q.Publish(context.Background(), "missing", msg); err == nil || !strings.Contains(err.Error(), "no consumer") {
		t.Fatalf("no-consumer err = %v", err)
	}
	// Nil message errors.
	if err := q.Publish(context.Background(), "events", nil); err == nil {
		t.Fatal("nil message should error")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume after cancel = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Consume did not return after cancel")
	}
}

func TestSyncErrors(t *testing.T) {
	q := newSyncQueue()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boom := errors.New("handler boom")
	var wg sync.WaitGroup
	start := func(topic string, h Handler) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = q.Consume(ctx, topic, "g", h)
		}()
		waitSyncSub(t, q, topic)
	}
	start("err", func(context.Context, *Message) error { return boom })
	if err := q.Publish(context.Background(), "err", &Message{Body: []byte("x")}); !errors.Is(err, boom) {
		t.Fatalf("handler error = %v, want boom", err)
	}
	start("panic", func(context.Context, *Message) error { panic("sync boom") })
	if err := q.Publish(context.Background(), "panic", &Message{Body: []byte("x")}); err == nil ||
		!strings.Contains(err.Error(), "handler panic") {
		t.Fatalf("panic err = %v", err)
	}
	if err := q.Consume(ctx, "nil", "g", nil); err == nil {
		t.Fatal("nil handler should error")
	}

	// Multiple subscribers all execute and errors are joined.
	var first, second atomic.Int32
	start("multi", func(context.Context, *Message) error { first.Add(1); return nil })
	start("multi", func(context.Context, *Message) error { second.Add(1); return boom })
	waitSyncSubs(t, q, "multi", 2)
	err := q.Publish(context.Background(), "multi", &Message{Body: []byte("x")})
	if !errors.Is(err, boom) || first.Load() != 1 || second.Load() != 1 {
		t.Fatalf("multi publish err=%v first=%d second=%d", err, first.Load(), second.Load())
	}
	cancel()
	wg.Wait()
}

func TestSyncDriverAndProduction(t *testing.T) {
	q, err := New(config.QueueConfig{Driver: "sync"}, nil)
	if err != nil {
		t.Fatalf("New sync: %v", err)
	}
	if _, ok := q.(*syncQueue); !ok {
		t.Fatalf("driver type = %T, want *syncQueue", q)
	}
	if err := CheckProduction(config.QueueConfig{Driver: "sync"}, "production"); err == nil {
		t.Fatal("sync driver should be rejected in production")
	}
	if err := CheckProduction(config.QueueConfig{Driver: "sync"}, "local"); err != nil {
		t.Fatalf("sync driver should be allowed in local: %v", err)
	}
}
