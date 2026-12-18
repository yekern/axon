package queue

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/yekern/axon/config"
)

func testFileDatabaseQueue(t *testing.T, retryMax int) (*databaseQueue, *gorm.DB) {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "queue.db")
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

type finishMarkerKey struct{}

type finishContextProbe struct {
	hasDeadline bool
	marker      string
}

func blockingFinishCallback(seen chan<- finishContextProbe, safety time.Duration) func(*gorm.DB) {
	return func(tx *gorm.DB) {
		ctx := tx.Statement.Context
		probe := finishContextProbe{}
		if ctx != nil {
			_, probe.hasDeadline = ctx.Deadline()
			probe.marker, _ = ctx.Value(finishMarkerKey{}).(string)
		}
		select {
		case seen <- probe:
		default:
		}
		if ctx == nil {
			tx.AddError(errors.New("finish callback has nil context"))
			return
		}
		select {
		case <-ctx.Done():
			tx.AddError(ctx.Err())
		case <-time.After(safety):
			tx.AddError(errors.New("finish context was not bounded"))
		}
	}
}

func TestDatabaseFinishBoundedWhenBlocked(t *testing.T) {
	cases := []struct {
		name     string
		outcome  Outcome
		register func(db *gorm.DB, name string, cb func(*gorm.DB))
	}{
		{
			name:    "ack",
			outcome: Ack,
			register: func(db *gorm.DB, name string, cb func(*gorm.DB)) {
				db.Callback().Delete().Before("gorm:delete").Register(name, cb)
			},
		},
		{
			name:    "retry",
			outcome: Retry,
			register: func(db *gorm.DB, name string, cb func(*gorm.DB)) {
				db.Callback().Update().Before("gorm:update").Register(name, cb)
			},
		},
		{
			name:    "dead_letter",
			outcome: DeadLetter,
			register: func(db *gorm.DB, name string, cb func(*gorm.DB)) {
				db.Callback().Create().Before("gorm:create").Register(name, cb)
			},
		},
	}
	modes := []struct {
		name       string
		parentFunc func(marker string) (context.Context, context.CancelFunc)
	}{
		{
			name: "canceled_parent",
			parentFunc: func(marker string) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.WithValue(context.Background(), finishMarkerKey{}, marker))
				cancel()
				return ctx, func() {}
			},
		},
		{
			name: "active_parent",
			parentFunc: func(marker string) (context.Context, context.CancelFunc) {
				return context.WithValue(context.Background(), finishMarkerKey{}, marker), func() {}
			},
		},
	}

	for _, tc := range cases {
		for _, mode := range modes {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				q, db := testFileDatabaseQueue(t, 2)
				q.finishTimeout = 40 * time.Millisecond
				publishCtx := context.Background()
				msg := &Message{ID: "finish-" + tc.name, Body: []byte("x")}
				if err := q.Publish(publishCtx, "events", msg); err != nil {
					t.Fatalf("Publish: %v", err)
				}
				job, ok, err := q.claim(publishCtx, "events")
				if err != nil || !ok {
					t.Fatalf("claim = %v, %v", ok, err)
				}
				token := ""
				if job.LockedBy != nil {
					token = *job.LockedBy
				}
				seen := make(chan finishContextProbe, 1)
				cbName := fmt.Sprintf("queue:test_block_%s_%s", tc.name, mode.name)
				tc.register(db, cbName, blockingFinishCallback(seen, time.Second))

				marker := "preserve-" + tc.name + "-" + mode.name
				parent, cleanup := mode.parentFunc(marker)
				defer cleanup()
				start := time.Now()
				err = q.finish(parent, job.ID, token, job.LockedEpoch, "events", msg, tc.outcome)
				elapsed := time.Since(start)
				if err == nil {
					t.Fatal("finish succeeded despite blocked callback")
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("finish error = %v, want context.DeadlineExceeded", err)
				}
				if elapsed > 500*time.Millisecond {
					t.Fatalf("finish blocked for %v, want bounded", elapsed)
				}
				select {
				case probe := <-seen:
					if !probe.hasDeadline {
						t.Fatal("finish callback context has no deadline")
					}
					if probe.marker != marker {
						t.Fatalf("finish callback marker = %q, want %q", probe.marker, marker)
					}
				case <-time.After(time.Second):
					t.Fatal("blocked finish callback did not run")
				}

				var row queueJob
				if err := db.Table(q.table).Where("id = ?", job.ID).First(&row).Error; err != nil {
					t.Fatalf("row missing after failed finish: %v", err)
				}
				if row.LockedBy == nil || *row.LockedBy != token || row.LockedEpoch != job.LockedEpoch {
					t.Fatalf("failed finish mutated row owner=%v epoch=%d, want %q/%d",
						row.LockedBy, row.LockedEpoch, token, job.LockedEpoch)
				}
				var dlq int64
				if err := db.Table(q.table).Where("topic = ?", "events.dlq").Count(&dlq).Error; err != nil {
					t.Fatalf("count dlq: %v", err)
				}
				if dlq != 0 {
					t.Fatalf("failed dead-letter left %d DLQ rows", dlq)
				}
			})
		}
	}
}

func TestDatabaseConsumeCloseBoundedBlockedFinish(t *testing.T) {
	q, db := testFileDatabaseQueue(t, 2)
	q.finishTimeout = 40 * time.Millisecond
	if err := q.Publish(context.Background(), "events", &Message{ID: "close-finish", Body: []byte("x")}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	seen := make(chan finishContextProbe, 1)
	db.Callback().Delete().Before("gorm:delete").Register(
		"queue:test_block_close_finish_ack",
		blockingFinishCallback(seen, time.Second),
	)

	ctx := context.WithValue(context.Background(), finishMarkerKey{}, "consume-marker")
	started := make(chan struct{})
	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- q.Consume(ctx, "events", "g", func(hctx context.Context, _ *Message) error {
			close(started)
			<-hctx.Done()
			return nil
		}, WithConcurrency(1))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}

	start := time.Now()
	closeErr := q.Close()
	elapsed := time.Since(start)
	if closeErr != nil {
		t.Fatalf("Close = %v, want nil with bounded finish", closeErr)
	}
	if elapsed > time.Second {
		t.Fatalf("Close waited %v for blocked finish, want bounded", elapsed)
	}
	select {
	case err := <-consumeErr:
		if err == nil {
			t.Fatal("Consume succeeded despite blocked finish")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Consume error = %v, want finish deadline error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume did not exit after Close with blocked finish")
	}
	select {
	case probe := <-seen:
		if !probe.hasDeadline {
			t.Fatal("finish callback after Close has no deadline")
		}
		if probe.marker != "consume-marker" {
			t.Fatalf("finish callback marker = %q, want consume-marker", probe.marker)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked finish callback did not run after Close")
	}
	var count int64
	if err := db.Table(q.table).Where("topic = ?", "events").Count(&count).Error; err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("blocked finish row count = %d, want 1 (row kept for lease recovery)", count)
	}
}
