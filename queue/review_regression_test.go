package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

func TestProcessRetryMaxNonPositiveDeadLettersImmediately(t *testing.T) {
	ctx := context.Background()
	fail := func(context.Context, *Message) error { return errors.New("boom") }
	for _, retryMax := range []int{0, -1} {
		msg := &Message{Attempts: 0}
		out, err := Process(ctx, msg, fail, retryMax)
		if out != DeadLetter || err == nil {
			t.Fatalf("retryMax=%d outcome=%v err=%v, want DeadLetter", retryMax, out, err)
		}
	}
	// Boundary: retryMax=2 retries once (Attempts 0), dead-letters on Attempts 1.
	if out, _ := Process(ctx, &Message{Attempts: 0}, fail, 2); out != Retry {
		t.Fatalf("attempt 0 retryMax=2 = %v, want Retry", out)
	}
	if out, _ := Process(ctx, &Message{Attempts: 1}, fail, 2); out != DeadLetter {
		t.Fatalf("attempt 1 retryMax=2 = %v, want DeadLetter", out)
	}
	// Panic follows the same exhausted path.
	panicHandler := func(context.Context, *Message) error { panic("boom") }
	if out, _ := Process(ctx, &Message{}, panicHandler, 0); out != DeadLetter {
		t.Fatalf("panic retryMax=0 = %v, want DeadLetter", out)
	}
}

func TestMemoryQueueConsumeHonorsCancellationWithPendingRetry(t *testing.T) {
	q := newMemoryQueue(100)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan struct{})
	var once bool
	handler := func(context.Context, *Message) error {
		if !once {
			once = true
			close(first)
		}
		return errors.New("retry forever unless cancelled")
	}
	done := make(chan error, 1)
	go func() {
		done <- q.Consume(ctx, "cancel-topic", "g", handler, WithConcurrency(1))
	}()
	time.Sleep(20 * time.Millisecond) // let the memory queue subscribe
	if err := q.Publish(context.Background(), "cancel-topic", &Message{ID: "m", Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not run")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("memory Consume did not return after cancellation")
	}
}

func TestRocketMQDelayAboveMaximumRejected(t *testing.T) {
	q := &rocketMQQueue{}
	err := q.Publish(context.Background(), "t", &Message{Body: []byte("x")}, WithDelay(24*time.Hour))
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Publish(24h delay) err = %v, want ErrUnsupported", err)
	}
}

func TestRedisQueueInstanceIDsDiffer(t *testing.T) {
	q1, _, _ := testQueue(t, 1)
	q2 := newRedisQueue(config.QueueConfig{
		Redis:    config.RedisQueueConfig{Stream: "events", Group: "g"},
		RetryMax: 1,
	}, q1.client)
	if q1.instanceID == "" || q1.instanceID == q2.instanceID {
		t.Fatalf("instance IDs = %q / %q, want distinct non-empty", q1.instanceID, q2.instanceID)
	}
}
