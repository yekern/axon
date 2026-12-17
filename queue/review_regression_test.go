//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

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

func TestDatabaseLeaseLostOnOwnershipChangeCancelsHandler(t *testing.T) {
	q, db := testDatabaseQueue(t, 1)
	q.lease = 60 * time.Millisecond
	q.renewTimeout = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	canceled := make(chan struct{})
	handler := func(hctx context.Context, _ *Message) error {
		close(started)
		<-hctx.Done()
		close(canceled)
		return hctx.Err()
	}
	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- q.Consume(ctx, "events", "g", handler, WithConcurrency(1))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	// Simulate another consumer/owner taking the row (RowsAffected == 0 on renew).
	if err := db.Table(q.table).Where("topic = ?", "events").Updates(map[string]any{
		"locked_by":    "other-owner",
		"locked_until": time.Now().Add(time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler context was not canceled after lease ownership loss")
	}
	cancel()
	select {
	case err := <-consumeErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not return after cancel")
	}
	var row queueJob
	if err := db.Table(q.table).Where("topic = ?", "events").First(&row).Error; err != nil {
		t.Fatalf("row should remain for the new owner: %v", err)
	}
	if row.LockedBy == nil || *row.LockedBy != "other-owner" {
		t.Fatalf("row owner = %v, want other-owner", row.LockedBy)
	}
}

func TestDatabaseRenewFailureCancelsHandlerAfterThreshold(t *testing.T) {
	q, db := testDatabaseQueue(t, 1)
	q.lease = 60 * time.Millisecond
	q.renewTimeout = 15 * time.Millisecond
	q.renewFailLimit = 2
	var calls atomic.Int32
	var hasDeadline atomic.Bool
	q.updateLease = func(ctx context.Context, _ uint64, _ string, _ time.Time) (int64, error) {
		if _, ok := ctx.Deadline(); ok {
			hasDeadline.Store(true)
		}
		calls.Add(1)
		return 0, errors.New("lease store unavailable")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	canceled := make(chan struct{})
	handler := func(hctx context.Context, _ *Message) error {
		close(started)
		<-hctx.Done()
		close(canceled)
		return hctx.Err()
	}
	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- q.Consume(ctx, "events", "g", handler, WithConcurrency(1))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler context not canceled after consecutive renew failures")
	}
	if !hasDeadline.Load() {
		t.Fatal("lease renewal did not use a bounded context with deadline")
	}
	if calls.Load() < 2 {
		t.Fatalf("renew attempts = %d, want at least 2 before cancellation", calls.Load())
	}
	cancel()
	select {
	case err := <-consumeErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not return")
	}
	// Lease loss must skip finish, leaving the row for recovery rather than acking
	// or overwriting another owner's work.
	var count int64
	if err := db.Table(q.table).Where("topic = ?", "events").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("row count after lost lease = %d, want 1", count)
	}
}

func TestDatabaseLongHandlerRenewsLease(t *testing.T) {
	q, db := testDatabaseQueue(t, 1)
	q.lease = 80 * time.Millisecond
	q.renewTimeout = 30 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	checked := make(chan bool, 1)
	handler := func(_ context.Context, _ *Message) error {
		var first queueJob
		if err := db.Table(q.table).Where("topic = ?", "events").First(&first).Error; err != nil {
			checked <- false
			return err
		}
		close(started)
		time.Sleep(3 * q.lease)
		var later queueJob
		if err := db.Table(q.table).Where("topic = ?", "events").First(&later).Error; err != nil {
			checked <- false
			return err
		}
		ok := first.LockedBy != nil && later.LockedBy != nil &&
			*first.LockedBy == *later.LockedBy &&
			later.LockedUntil != nil && later.LockedUntil.After(time.Now())
		checked <- ok
		return nil
	}
	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- q.Consume(ctx, "events", "g", handler, WithConcurrency(1))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	select {
	case ok := <-checked:
		if !ok {
			t.Fatal("lease was not renewed while long handler was running")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not finish")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int64
		if err := db.Table(q.table).Where("topic = ?", "events").Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("acked row was not deleted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-consumeErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Consume error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not return")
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

func TestDatabaseQueueFencingRejectsOldOwnerWrites(t *testing.T) {
	q, db := testDatabaseQueue(t, 1)
	ctx := context.Background()
	for i, outcome := range []Outcome{Ack, Retry, DeadLetter} {
		topic := fmt.Sprintf("fence-%d", i)
		if err := q.Publish(ctx, topic, &Message{ID: "1", Body: []byte("x")}); err != nil {
			t.Fatalf("Publish: %v", err)
		}
		job, ok, err := q.claim(ctx, topic)
		if err != nil || !ok {
			t.Fatalf("claim = %v, %v, %v", job, ok, err)
		}
		if job.LockedBy == nil || job.LockedEpoch == 0 {
			t.Fatalf("claimed job missing fence fields: %+v", job)
		}
		oldToken, oldEpoch := *job.LockedBy, job.LockedEpoch
		if err := db.Table(q.table).Where("id = ?", job.ID).Updates(map[string]any{
			"locked_by":    "new-owner",
			"locked_epoch": oldEpoch + 1,
			"locked_until": time.Now().Add(time.Minute),
		}).Error; err != nil {
			t.Fatal(err)
		}
		err = q.finish(ctx, job.ID, oldToken, oldEpoch, topic, &Message{ID: "1", Body: []byte("x")}, outcome)
		if !errors.Is(err, errLeaseLost) {
			t.Fatalf("old owner %v finish = %v, want errLeaseLost", outcome, err)
		}
		var row queueJob
		if err := db.Table(q.table).Where("id = ?", job.ID).First(&row).Error; err != nil {
			t.Fatalf("row disappeared after stale %v: %v", outcome, err)
		}
		if row.LockedBy == nil || *row.LockedBy != "new-owner" || row.LockedEpoch != oldEpoch+1 {
			t.Fatalf("stale %v mutated row: %+v", outcome, row)
		}
		var dlq int64
		if err := db.Table(q.table).Where("topic = ?", topic+".dlq").Count(&dlq).Error; err != nil {
			t.Fatal(err)
		}
		if dlq != 0 {
			t.Fatalf("stale %v created %d DLQ rows", outcome, dlq)
		}
	}

	// Reclaim after expiry increments the fencing epoch monotonically.
	topic := "fence-reclaim"
	if err := q.Publish(ctx, topic, &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	first, ok, err := q.claim(ctx, topic)
	if err != nil || !ok {
		t.Fatalf("first claim = %v, %v, %v", first, ok, err)
	}
	if err := db.Table(q.table).Where("id = ?", first.ID).
		Update("locked_until", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	second, ok, err := q.claim(ctx, topic)
	if err != nil || !ok {
		t.Fatalf("second claim = %v, %v, %v", second, ok, err)
	}
	if second.LockedEpoch <= first.LockedEpoch {
		t.Fatalf("fencing epoch did not increase: first=%d second=%d", first.LockedEpoch, second.LockedEpoch)
	}
	if second.LockedBy == nil || first.LockedBy == nil || *second.LockedBy == *first.LockedBy {
		t.Fatalf("reclaim did not rotate owner token: first=%+v second=%+v", first, second)
	}

	// Poisoned old-owner DLQ move is fenced too.
	poisonTopic := "fence-poison"
	now := time.Now()
	if err := db.Table(q.table).Create(&queueJob{
		Topic: poisonTopic, Payload: []byte("not-json"), AvailableAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	poison, ok, err := q.claim(ctx, poisonTopic)
	if err != nil || !ok {
		t.Fatalf("poison claim = %v, %v, %v", poison, ok, err)
	}
	if err := db.Table(q.table).Where("id = ?", poison.ID).Updates(map[string]any{
		"locked_by": "new-owner", "locked_epoch": poison.LockedEpoch + 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := q.deadLetterPoison(ctx, poison, poisonTopic); !errors.Is(err, errLeaseLost) {
		t.Fatalf("stale poison DLQ = %v, want errLeaseLost", err)
	}
	var poisonDLQ int64
	if err := db.Table(q.table).Where("topic = ?", poisonTopic+".dlq").Count(&poisonDLQ).Error; err != nil {
		t.Fatal(err)
	}
	if poisonDLQ != 0 {
		t.Fatalf("stale poison holder created %d DLQ rows", poisonDLQ)
	}
}
