package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/queue/internal/consumers"
)

func waitForMemorySub(t *testing.T, q *memoryQueue, topic string, want int) {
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
			t.Fatalf("memory subscribers for %q = %d, want %d", topic, n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForSyncSub(t *testing.T, q *syncQueue, topic string, want int) {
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
			t.Fatalf("sync subscribers for %q = %d, want %d", topic, n, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMemoryQueueCloseCancelsConsumer(t *testing.T) {
	q := newMemoryQueue(3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "close-memory", "g", func(hctx context.Context, _ *Message) error {
			close(started)
			<-hctx.Done()
			return hctx.Err()
		})
	}()
	waitForMemorySub(t, q, "close-memory", 1)
	if err := q.Publish(context.Background(), "close-memory", &Message{ID: "m1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("memory handler did not start")
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("memory Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("memory Consume did not exit after Close")
	}
}

func TestSyncQueueCloseCancelsConsumer(t *testing.T) {
	q := newSyncQueue()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "close-sync", "g", func(context.Context, *Message) error { return nil })
	}()
	waitForSyncSub(t, q, "close-sync", 1)
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("sync Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("sync Consume did not exit after Close")
	}
}

func TestRedisQueueCloseCancelsConsumer(t *testing.T) {
	q, _, _ := testQueue(t, 3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "close-redis", "g", func(hctx context.Context, _ *Message) error {
			close(started)
			<-hctx.Done()
			return hctx.Err()
		})
	}()
	if err := q.Publish(context.Background(), "close-redis", &Message{ID: "r1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("redis handler did not start")
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("redis Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("redis Consume did not exit after Close")
	}
}

func TestDatabaseQueueCloseCancelsConsumer(t *testing.T) {
	q, _ := testDatabaseQueue(t, 3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "close-db", "g", func(hctx context.Context, _ *Message) error {
			close(started)
			<-hctx.Done()
			return hctx.Err()
		})
	}()
	if err := q.Publish(context.Background(), "close-db", &Message{ID: "d1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("database handler did not start")
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("database Consume err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("database Consume did not exit after Close")
	}
}

func TestQueueCloseRejectsNewConsume(t *testing.T) {
	cases := []struct {
		name string
		open func(t *testing.T) Queue
	}{
		{"memory", func(*testing.T) Queue { return newMemoryQueue(1) }},
		{"sync", func(*testing.T) Queue { return newSyncQueue() }},
		{"redis", func(t *testing.T) Queue { q, _, _ := testQueue(t, 1); return q }},
		{"database", func(t *testing.T) Queue { q, _ := testDatabaseQueue(t, 1); return q }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.open(t)
			if err := q.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			errCh := make(chan error, 1)
			go func() {
				errCh <- q.Consume(context.Background(), "after-close", "g", func(context.Context, *Message) error { return nil })
			}()
			select {
			case err := <-errCh:
				if err == nil {
					t.Fatal("Consume after Close succeeded, want error")
				}
			case <-time.After(time.Second):
				t.Fatal("Consume after Close blocked")
			}
		})
	}
}

func TestQueueCloseBoundsBlockedHandler(t *testing.T) {
	q := newMemoryQueue(1)
	q.consumers = consumers.NewWithTimeout(50 * time.Millisecond)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(context.Background(), "blocked-handler", "g", func(context.Context, *Message) error {
			close(started)
			<-release
			return nil
		})
	}()
	waitForMemorySub(t, q, "blocked-handler", 1)
	if err := q.Publish(context.Background(), "blocked-handler", &Message{ID: "b1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("blocked handler did not start")
	}
	start := time.Now()
	err := q.Close()
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Close error = %v, want bounded timeout error", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("Close waited %v for blocked handler, want bounded", elapsed)
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume after blocked handler = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Consume did not exit after blocked handler returned")
	}
}
