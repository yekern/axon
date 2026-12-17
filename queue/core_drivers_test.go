package queue

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func TestCoreSyncDriverPublishConsume(t *testing.T) {
	q, err := New(config.QueueConfig{Driver: "sync", RetryMax: 2}, nil)
	if err != nil {
		t.Fatalf("New sync queue: %v", err)
	}
	defer q.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "core.sync", "group", func(_ context.Context, m *Message) error {
			got <- m
			return nil
		})
	}()
	deadline := time.Now().Add(time.Second)
	for {
		if err := q.Publish(context.Background(), "core.sync", &Message{ID: "sync-1", Body: []byte("payload")}); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("Publish sync: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case m := <-got:
		if m == nil || m.ID != "sync-1" || !strings.EqualFold(string(m.Body), "payload") {
			t.Fatalf("consumed message = %+v", m)
		}
	case <-time.After(time.Second):
		t.Fatal("sync handler was not invoked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sync consumer did not stop")
	}
}
