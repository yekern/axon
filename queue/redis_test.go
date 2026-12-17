package queue

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

func testQueue(t *testing.T, retryMax int) (*redisQueue, *goredis.Client, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { client.Close() })
	q := newRedisQueue(config.QueueConfig{
		Redis:    config.RedisQueueConfig{Stream: "events", Group: "g"},
		RetryMax: retryMax,
	}, client)
	return q, client, mr
}

// consume starts a consumer and returns a channel of received messages.
func consume(t *testing.T, q *redisQueue, handler Handler) <-chan *Message {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	got := make(chan *Message, 16)
	go func() {
		_ = q.Consume(ctx, "", "", func(ctx context.Context, m *Message) error {
			got <- m
			return handler(ctx, m)
		})
	}()
	// give the consumer a moment to create the group and start reading
	time.Sleep(100 * time.Millisecond)
	return got
}

func TestRedis(t *testing.T) {
	q, _, _ := testQueue(t, 3)
	got := consume(t, q, func(context.Context, *Message) error { return nil })

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("hello")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case m := <-got:
		if string(m.Body) != "hello" || m.ID != "1" {
			t.Fatalf("msg = %+v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message received")
	}
}

func TestAck(t *testing.T) {
	q, _, _ := testQueue(t, 3)
	// handler always acks; an acked message must not be redelivered
	var calls atomic.Int32
	consume(t, q, func(context.Context, *Message) error {
		calls.Add(1)
		return nil
	})

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	// wait for the single delivery
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && calls.Load() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	// give any (buggy) redelivery time to appear
	time.Sleep(500 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("acked message delivered %d times, want 1", n)
	}
}

func TestRetryDLQ(t *testing.T) {
	q, client, _ := testQueue(t, 3)
	var calls atomic.Int32
	consume(t, q, func(context.Context, *Message) error {
		calls.Add(1)
		return errors.New("fail")
	})

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	// handler fails every time: Attempts 0,1,2 → Retry; Attempts 3 → DeadLetter.
	// Wait until the DLQ has the message.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		n, err := client.XLen(context.Background(), "events.dlq").Result()
		if err == nil && n == 1 {
			return // dead-lettered
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("message not dead-lettered after %d calls", calls.Load())
}

func TestDelay(t *testing.T) {
	q, client, _ := testQueue(t, 3)
	got := consume(t, q, func(context.Context, *Message) error { return nil })

	// publish with a short delay
	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("d")}, WithDelay(300*time.Millisecond)); err != nil {
		t.Fatalf("Publish delay: %v", err)
	}

	// not delivered immediately
	select {
	case m := <-got:
		t.Fatalf("delivered too early: %+v", m)
	case <-time.After(100 * time.Millisecond):
	}

	// delivered after the delay
	select {
	case m := <-got:
		if string(m.Body) != "d" {
			t.Fatalf("body = %q", m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("delayed message never delivered")
	}

	_ = client
}

func TestRedisPublishBeforeConsume(t *testing.T) {
	q, _, _ := testQueue(t, 3)
	if err := q.Publish(context.Background(), "events", &Message{ID: "pre", Body: []byte("early")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	got := consume(t, q, func(context.Context, *Message) error { return nil })
	select {
	case m := <-got:
		if m.ID != "pre" {
			t.Fatalf("msg = %+v", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pre-published message was not delivered")
	}
}

func TestRedisPoisonGoesToDLQAndConsumerContinues(t *testing.T) {
	q, client, _ := testQueue(t, 3)
	got := consume(t, q, func(context.Context, *Message) error { return nil })
	if err := client.XAdd(context.Background(), &goredis.XAddArgs{
		Stream: "events",
		Values: map[string]interface{}{"data": "{not-json"},
	}).Err(); err != nil {
		t.Fatalf("XAdd poison: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if n, err := client.XLen(context.Background(), "events.dlq").Result(); err == nil && n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("poison message not dead-lettered")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := q.Publish(context.Background(), "events", &Message{ID: "good", Body: []byte("ok")}); err != nil {
		t.Fatalf("Publish good: %v", err)
	}
	select {
	case m := <-got:
		if m.ID != "good" {
			t.Fatalf("got %+v, want good", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("consumer stopped after poison message")
	}
}
