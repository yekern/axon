package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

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
	if q1.consumerName("g", 0) == q2.consumerName("g", 0) || q1.consumerName("g", 0) == q1.consumerName("g", 1) {
		t.Fatalf("consumer names not distinct: %q / %q / %q",
			q1.consumerName("g", 0), q1.consumerName("g", 1), q2.consumerName("g", 0))
	}
}

func TestRedisBatchMarksAllInflightBeforeHandling(t *testing.T) {
	q, client, _ := testQueue(t, 1)
	ctx := context.Background()
	if err := q.ensureGroup(ctx, "events", "g"); err != nil {
		t.Fatal(err)
	}
	entries := []goredis.XMessage{
		{ID: "1-0", Values: map[string]interface{}{"data": []byte(`{"id":"1"}`)}},
		{ID: "2-0", Values: map[string]interface{}{"data": []byte(`{"id":"2"}`)}},
	}
	secondMarked := false
	var handled []string
	q.handleEntries(ctx, "events", "g", entries, func(_ context.Context, m *Message) error {
		if m.ID == "1" {
			secondMarked = q.isInflight("events", "2-0")
		}
		handled = append(handled, m.ID)
		return nil
	})
	if !secondMarked {
		t.Fatal("second entry was not marked inflight while first handler was running")
	}
	if len(handled) != 2 || handled[0] != "1" || handled[1] != "2" {
		t.Fatalf("handled = %v, want [1 2]", handled)
	}
	for _, entry := range entries {
		if q.isInflight("events", entry.ID) {
			t.Fatalf("entry %s remained inflight after batch", entry.ID)
		}
	}
	_ = client
}

func TestRedisSlowBatchReclaimDoesNotDuplicate(t *testing.T) {
	q, client, mr := testQueue(t, 3)
	ctx := context.Background()
	if err := q.ensureGroup(ctx, "events", "g"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := q.Publish(ctx, "events", &Message{ID: fmt.Sprintf("m%d", i), Body: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	streams, err := client.XReadGroup(ctx, &goredis.XReadGroupArgs{
		Group: "g", Consumer: "orig", Streams: []string{"events", ">"}, Count: 10, Block: 0,
	}).Result()
	if err != nil || len(streams) != 1 || len(streams[0].Messages) != 2 {
		t.Fatalf("XReadGroup = %+v, %v", streams, err)
	}
	entries := streams[0].Messages

	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	seen := map[string]int{}
	record := func(id string) {
		mu.Lock()
		seen[id]++
		mu.Unlock()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.handleEntries(ctx, "events", "g", entries, func(_ context.Context, m *Message) error {
			record(m.ID)
			if m.ID == "m0" {
				close(started)
				<-release
			}
			return nil
		})
	}()
	<-started
	mr.FastForward(31 * time.Second)
	q.reclaimPending(ctx, "events", "g", "other", func(_ context.Context, m *Message) error {
		record(m.ID)
		return nil
	})
	close(release)
	<-done

	mu.Lock()
	defer mu.Unlock()
	if seen["m0"] != 1 || seen["m1"] != 1 || len(seen) != 2 {
		t.Fatalf("processed counts = %v, want m0=1 m1=1", seen)
	}
}

func TestRedisStreamMaxLenRetention(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { client.Close() })
	q := newRedisQueue(config.QueueConfig{
		Redis: config.RedisQueueConfig{
			Stream:       "events",
			Group:        "g",
			StreamMaxLen: 5,
		},
	}, client)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		if err := q.Publish(ctx, "trim-events", &Message{ID: fmt.Sprintf("m%d", i), Body: []byte("x")}); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	n, err := client.XLen(ctx, "trim-events").Result()
	if err != nil {
		t.Fatal(err)
	}
	if n > 5 {
		t.Fatalf("stream length = %d, want <= 5", n)
	}
	// Zero/unset max len falls back to the bounded default.
	qDefault := newRedisQueue(config.QueueConfig{}, client)
	if qDefault.streamMaxLen != defaultRedisStreamMaxLen {
		t.Fatalf("default streamMaxLen = %d, want %d", qDefault.streamMaxLen, defaultRedisStreamMaxLen)
	}
}

func TestRedisInflightAtomicClaim(t *testing.T) {
	q, _, _ := testQueue(t, 1)
	if !q.claimInflight("events", "1-0") {
		t.Fatal("first claim should succeed")
	}
	if q.claimInflight("events", "1-0") {
		t.Fatal("second claim of same inflight entry should fail")
	}
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if q.claimInflight("events", "race") {
				claimed.Add(1)
			}
		}()
	}
	wg.Wait()
	if claimed.Load() != 1 {
		t.Fatalf("atomic claim successes = %d, want 1", claimed.Load())
	}
}
