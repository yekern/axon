package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/yekern/axon/config"
)

var queueTestDBSeq atomic.Uint64

func openQueueTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:queue-test-%d?mode=memory&cache=shared", queueTestDBSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func testDatabaseQueue(t *testing.T, retryMax int) (*databaseQueue, *gorm.DB) {
	t.Helper()
	db := openQueueTestDB(t)
	q, err := newDatabaseQueue(config.QueueConfig{
		Driver:   "database",
		RetryMax: retryMax,
		Database: config.QueueDatabaseConfig{Table: "queue_jobs", PollInterval: 10 * time.Millisecond},
	}, db, "local")
	if err != nil {
		t.Fatalf("newDatabaseQueue: %v", err)
	}
	return q, db
}

func TestDatabase(t *testing.T) {
	q, db := testDatabaseQueue(t, 3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *Message, 1)
	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- q.Consume(ctx, "events", "g", func(_ context.Context, m *Message) error {
			got <- m
			return nil
		})
	}()

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("hello")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	select {
	case m := <-got:
		if m.ID != "1" || string(m.Body) != "hello" || m.Timestamp.IsZero() {
			t.Fatalf("message = %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message not delivered")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int64
		if err := db.Table(q.table).Where("topic = ?", "events").Count(&count).Error; err != nil {
			t.Fatalf("count: %v", err)
		}
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("acked row not deleted (count=%d)", count)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	if err := <-consumeErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("Consume after cancel = %v, want context.Canceled", err)
	}

	// Custom table name is migrated.
	db2 := openQueueTestDB(t)
	q2, err := newDatabaseQueue(config.QueueConfig{
		Driver:   "database",
		Database: config.QueueDatabaseConfig{Table: "custom_jobs", PollInterval: 10 * time.Millisecond},
	}, db2, "local")
	if err != nil {
		t.Fatalf("custom table queue: %v", err)
	}
	if !db2.Migrator().HasTable(q2.table) {
		t.Fatalf("custom table %q not created", q2.table)
	}
	// Invalid table names (SQL injection attempts) fail to open.
	if _, err := newDatabaseQueue(config.QueueConfig{
		Database: config.QueueDatabaseConfig{Table: "queue_jobs; DROP TABLE users"},
	}, db2, "local"); err == nil {
		t.Fatal("invalid table name should fail")
	}
}

func TestDatabaseRetryDLQ(t *testing.T) {
	q, db := testDatabaseQueue(t, 3)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var calls atomic.Int32
	var mu sync.Mutex
	var attempts []int
	go func() {
		_ = q.Consume(ctx, "events", "g", func(_ context.Context, m *Message) error {
			calls.Add(1)
			mu.Lock()
			attempts = append(attempts, m.Attempts)
			mu.Unlock()
			return errors.New("fail")
		})
	}()

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var dlq int64
		if err := db.Table(q.table).Where("topic = ?", "events.dlq").Count(&dlq).Error; err != nil {
			t.Fatalf("dlq count: %v", err)
		}
		if dlq == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("message not dead-lettered (calls=%d)", calls.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for i, a := range attempts {
		if a != i {
			t.Fatalf("attempts = %v, want 0,1,2", attempts)
		}
	}
	var original int64
	if err := db.Table(q.table).Where("topic = ?", "events").Count(&original).Error; err != nil || original != 0 {
		t.Fatalf("original rows = %d, %v", original, err)
	}
}

func TestDatabaseDelay(t *testing.T) {
	q, _ := testDatabaseQueue(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *Message, 1)
	go func() {
		_ = q.Consume(ctx, "events", "g", func(_ context.Context, m *Message) error {
			got <- m
			return nil
		})
	}()

	if err := q.Publish(context.Background(), "events", &Message{ID: "1", Body: []byte("d")}, WithDelay(250*time.Millisecond)); err != nil {
		t.Fatalf("Publish delay: %v", err)
	}
	select {
	case m := <-got:
		t.Fatalf("delivered too early: %+v", m)
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case m := <-got:
		if string(m.Body) != "d" {
			t.Fatalf("body = %q", m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("delayed message not delivered")
	}
}

func TestDatabaseConcurrent(t *testing.T) {
	q, _ := testDatabaseQueue(t, 1)
	const total = 10
	for i := 0; i < total; i++ {
		msg := &Message{ID: string(rune('a' + i)), Body: []byte("x")}
		if err := q.Publish(context.Background(), "events", msg); err != nil {
			t.Fatalf("Publish %d: %v", i, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	seen := make(map[string]int)
	done := make(chan struct{})
	handler := func(_ context.Context, m *Message) error {
		mu.Lock()
		seen[m.ID]++
		if len(seen) == total {
			select {
			case <-done:
			default:
				close(done)
			}
		}
		mu.Unlock()
		return nil
	}
	go func() {
		_ = q.Consume(ctx, "events", "g", handler, WithConcurrency(3))
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		mu.Lock()
		t.Fatalf("concurrent processing timed out: %v", seen)
		mu.Unlock()
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != total {
		t.Fatalf("seen %d ids, want %d: %v", len(seen), total, seen)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("message %q processed %d times", id, n)
		}
	}
}

func TestDatabaseDriverAndProduction(t *testing.T) {
	if _, err := NewWithDeps(config.QueueConfig{Driver: "database"}, Deps{}); err == nil {
		t.Fatal("database driver without DB should error")
	}
	if _, err := New(config.QueueConfig{Driver: "database"}, nil); err == nil {
		t.Fatal("database driver through redis-only New should error")
	}
	if err := CheckProduction(config.QueueConfig{Driver: "database"}, "production"); err != nil {
		t.Fatalf("database driver should be allowed in production: %v", err)
	}

	// Production never auto-migrates: the table must be created by
	// `axon migrate` (EnsureDatabaseQueueTable), otherwise use reports a clear
	// error until migration runs.
	db := openQueueTestDB(t)
	cfg := config.QueueConfig{
		Driver:   "database",
		Database: config.QueueDatabaseConfig{Table: "prod_queue_jobs", PollInterval: 5 * time.Millisecond},
	}
	q, err := newDatabaseQueue(cfg, db, "production")
	if err != nil {
		t.Fatalf("production open: %v", err)
	}
	if db.Migrator().HasTable("prod_queue_jobs") {
		t.Fatal("production open must not auto-migrate the queue table")
	}
	if err := q.Publish(context.Background(), "t", &Message{Body: []byte("x")}); err == nil ||
		!strings.Contains(err.Error(), "axon migrate") {
		t.Fatalf("publish before migrate err = %v", err)
	}
	if err := EnsureDatabaseQueueTable(db, "prod_queue_jobs"); err != nil {
		t.Fatalf("EnsureDatabaseQueueTable: %v", err)
	}
	if err := q.Publish(context.Background(), "t", &Message{ID: "1", Body: []byte("x")}); err != nil {
		t.Fatalf("publish after migrate: %v", err)
	}
}

func TestDatabasePoisonGoesToDLQAndConsumerContinues(t *testing.T) {
	q, db := testDatabaseQueue(t, 3)
	if err := db.Table(q.table).Create(&queueJob{
		Topic:       "events",
		Payload:     []byte("{bad"),
		AvailableAt: time.Now(),
	}).Error; err != nil {
		t.Fatalf("insert poison: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan *Message, 1)
	go func() {
		_ = q.Consume(ctx, "events", "g", func(_ context.Context, m *Message) error {
			got <- m
			return nil
		})
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var dlq int64
		if err := db.Table(q.table).Where("topic = ?", "events.dlq").Count(&dlq).Error; err != nil {
			t.Fatalf("dlq count: %v", err)
		}
		if dlq == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("poison row not dead-lettered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := q.Publish(context.Background(), "events", &Message{ID: "good", Body: []byte("ok")}); err != nil {
		t.Fatalf("publish good: %v", err)
	}
	select {
	case m := <-got:
		if m.ID != "good" {
			t.Fatalf("got %+v, want good", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("consumer stopped after poison row")
	}
}
