package queue

import (
	"context"
	"testing"
	"time"
)

func TestRedisPublishNilAndDefaultStream(t *testing.T) {
	q, client, _ := testQueue(t, 1)
	ctx := context.Background()
	if err := q.Publish(ctx, "events", nil); err == nil {
		t.Fatal("Publish(nil) should error")
	}
	got := consume(t, q, func(context.Context, *Message) error { return nil })
	if err := q.Publish(ctx, "", &Message{ID: "def", Body: []byte("default-stream")}); err != nil {
		t.Fatalf("Publish default stream: %v", err)
	}
	select {
	case m := <-got:
		if string(m.Body) != "default-stream" {
			t.Fatalf("delivered %q", m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("message published with empty topic was not delivered to default stream")
	}
	if n, err := client.XLen(ctx, "events").Result(); err != nil || n == 0 {
		t.Fatalf("default stream length = %d, %v", n, err)
	}
}

func TestRedisDelayedIdenticalMessagesBothDelivered(t *testing.T) {
	q, client, _ := testQueue(t, 1)
	got := consume(t, q, func(context.Context, *Message) error { return nil })
	ctx := context.Background()
	fixed := time.Unix(1700000000, 0).UTC()
	for range 2 {
		if err := q.Publish(ctx, "events", &Message{ID: "dup", Body: []byte("same"), Timestamp: fixed}, WithDelay(50*time.Millisecond)); err != nil {
			t.Fatalf("Publish delayed: %v", err)
		}
	}
	for i := range 2 {
		select {
		case m := <-got:
			if string(m.Body) != "same" {
				t.Fatalf("msg %d body = %q", i, m.Body)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("only %d of 2 identical delayed messages delivered", i)
		}
	}
	// The Lua move script consumes both the ZSET entry and the payload hash
	// atomically; no orphaned delayed state remains.
	if zc, err := client.ZCard(context.Background(), delayKey("events")).Result(); err != nil || zc != 0 {
		t.Fatalf("delay ZSET remaining = %d, %v", zc, err)
	}
	if hl, err := client.HLen(context.Background(), delayPayloadKey("events")).Result(); err != nil || hl != 0 {
		t.Fatalf("delay payload HASH remaining = %d, %v", hl, err)
	}
}

func TestMemoryPublishNil(t *testing.T) {
	m := newMemoryQueue(1)
	if err := m.Publish(context.Background(), "t", nil); err == nil {
		t.Fatal("memory Publish(nil) should error")
	}
}
