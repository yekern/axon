package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/lease"
)

const (
	defaultQueueTable        = "queue_jobs"
	defaultPoll              = 100 * time.Millisecond
	queueLease               = 30 * time.Second
	defaultRenewFailLimit    = 2
	defaultRenewTimeoutLimit = 5 * time.Second
)

var errLeaseLost = errors.New("queue: database lease lost")

var queueTableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type queueJob struct {
	ID          uint64     `gorm:"primaryKey;autoIncrement"`
	Topic       string     `gorm:"size:191;not null;index"`
	Payload     []byte     `gorm:"not null"`
	AvailableAt time.Time  `gorm:"not null;index"`
	LockedUntil *time.Time `gorm:"index"`
	LockedBy    *string    `gorm:"size:64;index"`      // lease owner token
	LockedEpoch uint64     `gorm:"not null;default:0"` // monotonic fencing epoch per row
}

// databaseQueue stores messages in a SQL table and polls for work. It uses a
// conditional UPDATE to claim rows (competing consumers) with a lease and
// renews the lease while a handler runs.
type databaseQueue struct {
	db       *gorm.DB
	table    string
	poll     time.Duration
	retryMax int
	lease    time.Duration
	ready    atomic.Bool

	renewFailLimit int
	renewTimeout   time.Duration
	// updateLease is a narrow seam used by tests to inject SQL failures or
	// ownership loss without swapping the whole DB; nil uses GORM directly.
	updateLease func(ctx context.Context, id uint64, token string, until time.Time) (int64, error)
}

func normalizeQueueTable(raw string) (string, error) {
	table := strings.TrimSpace(raw)
	if table == "" {
		table = defaultQueueTable
	}
	if !queueTableName.MatchString(table) {
		return "", fmt.Errorf("queue: invalid database queue table %q", table)
	}
	return table, nil
}

// EnsureDatabaseQueueTable creates/updates the database queue table using the
// framework's GORM migrator. It is called by `axon migrate` (production path)
// and by the driver itself in non-production environments. It is idempotent.
func EnsureDatabaseQueueTable(db *gorm.DB, table string) error {
	if db == nil {
		return errors.New("queue: database driver requires a database connection")
	}
	name, err := normalizeQueueTable(table)
	if err != nil {
		return err
	}
	if err := db.Table(name).AutoMigrate(&queueJob{}); err != nil {
		return fmt.Errorf("queue: migrate database queue table %s: %w", name, err)
	}
	return nil
}

func newDatabaseQueue(cfg config.QueueConfig, db *gorm.DB, env string) (*databaseQueue, error) {
	if db == nil {
		return nil, errors.New("queue: database driver requires a database connection")
	}
	table, err := normalizeQueueTable(cfg.Database.Table)
	if err != nil {
		return nil, err
	}
	poll := cfg.Database.PollInterval
	if poll <= 0 {
		poll = defaultPoll
	}
	q := &databaseQueue{
		db:             db,
		table:          table,
		poll:           poll,
		retryMax:       cfg.RetryMax,
		lease:          queueLease,
		renewFailLimit: defaultRenewFailLimit,
	}
	if env != "production" {
		if err := EnsureDatabaseQueueTable(db, table); err != nil {
			return nil, err
		}
		q.ready.Store(true)
	} else if db.Migrator().HasTable(table) {
		q.ready.Store(true)
	}
	return q, nil
}

func (q *databaseQueue) checkTable() error {
	if q.ready.Load() {
		return nil
	}
	if !q.db.Migrator().HasTable(q.table) {
		return fmt.Errorf("queue: database table %q does not exist; run `axon migrate`", q.table)
	}
	q.ready.Store(true)
	return nil
}

// databaseDriver uses the framework database connection injected through
// Deps.DB (bootstrap passes app.DB() via NewWithDeps).
type databaseDriver struct{}

func (databaseDriver) Name() string { return "database" }
func (databaseDriver) Open(_ config.QueueConfig, _ *goredis.Client) (Queue, error) {
	return nil, errors.New("queue: database driver requires a database connection (use queue.NewWithDeps)")
}

func (databaseDriver) OpenWithDeps(cfg config.QueueConfig, deps Deps) (Queue, error) {
	return newDatabaseQueue(cfg, deps.DB, deps.Env)
}

func (q *databaseQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	if msg == nil {
		return errors.New("queue: database publish with nil message")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := q.checkTable(); err != nil {
		return err
	}
	o := resolvePublishOptions(opts)
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("queue: marshal: %w", err)
	}
	available := time.Now()
	if o.Delay > 0 {
		available = available.Add(o.Delay)
	}
	job := queueJob{Topic: topic, Payload: payload, AvailableAt: available}
	if err := q.db.WithContext(ctx).Table(q.table).Create(&job).Error; err != nil {
		return fmt.Errorf("queue: database publish: %w", err)
	}
	return nil
}

func (q *databaseQueue) Consume(ctx context.Context, topic, _ string, handler Handler, opts ...ConsumeOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := q.checkTable(); err != nil {
		return err
	}
	if handler == nil {
		return errors.New("queue: database consumer handler is nil")
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// One poller claims work and hands rows to a bounded worker pool. Polling
	// from every worker goroutine multiplied idle DB queries by concurrency
	// (N queries per poll interval); now idle load is one query per interval
	// regardless of concurrency, and the semaphore bounds claimed-but-unstarted
	// work so leases are renewed as soon as a worker picks a job up.
	jobs := make(chan *queueJob)
	sem := make(chan struct{}, o.Concurrency)
	var (
		errOnce  sync.Once
		firstErr error
	)
	fail := func(err error) {
		if err == nil {
			return
		}
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	var wg sync.WaitGroup
	for range o.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.worker(ctx, topic, jobs, sem, handler, fail)
		}()
	}
	pollerDone := make(chan struct{})
	go func() {
		defer close(pollerDone)
		defer close(jobs)
		q.pollLoop(ctx, topic, jobs, sem, fail)
	}()

	<-ctx.Done()
	<-pollerDone
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func (q *databaseQueue) pollLoop(ctx context.Context, topic string, jobs chan<- *queueJob, sem chan struct{}, fail func(error)) {
	for {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		job, ok, err := q.claim(ctx, topic)
		if err != nil {
			<-sem
			fail(err)
			return
		}
		if !ok {
			<-sem
			timer := time.NewTimer(q.poll)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		select {
		case jobs <- job:
		case <-ctx.Done():
			<-sem
			return
		}
	}
}

func (q *databaseQueue) worker(ctx context.Context, topic string, jobs <-chan *queueJob, sem chan struct{}, handler Handler, fail func(error)) {
	for {
		select {
		case job, ok := <-jobs:
			if !ok {
				return
			}
			if err := q.processClaimed(ctx, topic, job, handler); err != nil && !errors.Is(err, errLeaseLost) {
				fail(err)
			}
			<-sem
		case <-ctx.Done():
			return
		}
	}
}

func (q *databaseQueue) processClaimed(ctx context.Context, topic string, job *queueJob, handler Handler) error {
	var msg Message
	if err := json.Unmarshal(job.Payload, &msg); err != nil {
		// Poisoned payload: move it to the DLQ instead of failing every poll and
		// wedging the whole topic.
		return q.deadLetterPoison(ctx, job, topic)
	}
	token := ""
	if job.LockedBy != nil {
		token = *job.LockedBy
	}
	epoch := job.LockedEpoch
	jobCtx, jobCancel := context.WithCancel(ctx)
	defer jobCancel()
	// The unified lease heartbeat renews this row's DB lease with a bounded
	// context and cancels the handler when the token/epoch stops matching.
	hb := lease.StartHeartbeat(jobCtx, lease.HeartbeatConfig{
		TTL:         q.lease,
		OpTimeout:   q.renewTimeoutDuration(),
		MaxFailures: q.renewFailLimit,
		Renew: func(renewCtx context.Context) (bool, error) {
			rows, err := q.updateLeaseRow(renewCtx, job.ID, token, epoch, time.Now().Add(q.lease))
			return rows > 0, err
		},
		OnLost: func(error) { jobCancel() },
	})
	outcome, _ := Process(jobCtx, &msg, handler, q.retryMax)
	hb.Stop()
	if hb.Lost() || hb.Err() != nil {
		// Ownership was lost; another consumer may already own/reprocess this row.
		// Do not ack, requeue, or dead-letter stale work over it.
		return errLeaseLost
	}
	return q.finish(ctx, job.ID, token, epoch, topic, &msg, outcome)
}

// deadLetterPoison moves an undecodable row to <topic>.dlq atomically, fenced
// by both the owner token and the row's monotonic lease epoch.
func (q *databaseQueue) deadLetterPoison(ctx context.Context, job *queueJob, topic string) error {
	token := ""
	if job.LockedBy != nil {
		token = *job.LockedBy
	}
	return q.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Table(q.table).
			Where("id = ? AND locked_by = ? AND locked_epoch = ?", job.ID, token, job.LockedEpoch).
			Delete(&queueJob{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errLeaseLost // lost ownership; another consumer handles it
		}
		return tx.Table(q.table).Create(&queueJob{
			Topic:       topic + ".dlq",
			Payload:     job.Payload,
			AvailableAt: time.Now(),
		}).Error
	})
}

func (q *databaseQueue) claim(ctx context.Context, topic string) (*queueJob, bool, error) {
	now := time.Now()
	var jobs []queueJob
	// Find (not Take/First) avoids GORM logging ErrRecordNotFound on every
	// empty poll.
	err := q.db.WithContext(ctx).Table(q.table).
		Where("topic = ? AND available_at <= ? AND (locked_until IS NULL OR locked_until < ?)", topic, now, now).
		Order("id ASC").
		Limit(1).
		Find(&jobs).Error
	if err != nil {
		return nil, false, fmt.Errorf("queue: database claim: %w", err)
	}
	if len(jobs) == 0 {
		return nil, false, nil
	}
	job := jobs[0]
	token, err := newLeaseToken()
	if err != nil {
		return nil, false, err
	}
	res := q.db.WithContext(ctx).Table(q.table).
		Where("id = ? AND (locked_until IS NULL OR locked_until < ?)", job.ID, now).
		Updates(map[string]any{
			"locked_until": now.Add(q.lease),
			"locked_by":    token,
			"locked_epoch": gorm.Expr("locked_epoch + 1"),
		})
	if res.Error != nil {
		return nil, false, fmt.Errorf("queue: database lock: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, false, nil // another consumer won the race
	}
	var claimed queueJob
	if err := q.db.WithContext(ctx).Table(q.table).
		Where("id = ? AND locked_by = ?", job.ID, token).
		First(&claimed).Error; err != nil {
		return nil, false, fmt.Errorf("queue: database lock read: %w", err)
	}
	job.LockedBy = &token
	job.LockedEpoch = claimed.LockedEpoch
	return &job, true, nil
}

func newLeaseToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("queue: lease token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func (q *databaseQueue) renewTimeoutDuration() time.Duration {
	if q.renewTimeout > 0 {
		return q.renewTimeout
	}
	timeout := defaultRenewTimeoutLimit
	if half := q.lease / 2; half > 0 && half < timeout {
		timeout = half
	}
	if timeout < time.Millisecond {
		timeout = time.Millisecond
	}
	return timeout
}

func (q *databaseQueue) updateLeaseRow(ctx context.Context, id uint64, token string, epoch uint64, until time.Time) (int64, error) {
	if q.updateLease != nil {
		return q.updateLease(ctx, id, token, until)
	}
	res := q.db.WithContext(ctx).Table(q.table).
		Where("id = ? AND locked_by = ? AND locked_epoch = ?", id, token, epoch).
		Update("locked_until", until)
	return res.RowsAffected, res.Error
}

func (q *databaseQueue) finish(ctx context.Context, id uint64, token string, epoch uint64, topic string, msg *Message, outcome Outcome) error {
	finCtx := ctx
	if finCtx == nil || finCtx.Err() != nil {
		finCtx = context.Background()
	}
	db := q.db.WithContext(finCtx).Table(q.table)
	switch outcome {
	case Ack:
		res := db.Where("id = ? AND locked_by = ? AND locked_epoch = ?", id, token, epoch).Delete(&queueJob{})
		if res.Error != nil {
			return fmt.Errorf("queue: database ack: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return errLeaseLost
		}
		return nil
	case Retry:
		msg.Attempts++
		payload, err := json.Marshal(msg)
		if err != nil {
			return fmt.Errorf("queue: marshal retry: %w", err)
		}
		res := db.Where("id = ? AND locked_by = ? AND locked_epoch = ?", id, token, epoch).Updates(map[string]any{
			"payload":      payload,
			"available_at": time.Now(),
			"locked_until": nil,
			"locked_by":    nil,
		})
		if res.Error != nil {
			return fmt.Errorf("queue: database requeue: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return errLeaseLost
		}
		return nil
	case DeadLetter:
		payload, err := json.Marshal(msg)
		if err != nil {
			return fmt.Errorf("queue: marshal dead-letter: %w", err)
		}
		err = q.db.WithContext(finCtx).Transaction(func(tx *gorm.DB) error {
			res := tx.Table(q.table).
				Where("id = ? AND locked_by = ? AND locked_epoch = ?", id, token, epoch).
				Delete(&queueJob{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return errLeaseLost // lost ownership; do not duplicate the DLQ row
			}
			return tx.Table(q.table).Create(&queueJob{
				Topic:       topic + ".dlq",
				Payload:     payload,
				AvailableAt: time.Now(),
			}).Error
		})
		if err != nil {
			return fmt.Errorf("queue: database dead-letter: %w", err)
		}
		return nil
	}
	return nil
}

func (q *databaseQueue) Close() error { return nil }

// Probe verifies the configured queue table exists (production requires
// `axon migrate` to have created it).
func (q *databaseQueue) Probe(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if q.db == nil {
		return errors.New("queue: database connection unavailable")
	}
	if err := q.db.WithContext(ctx).Exec("SELECT 1").Error; err != nil {
		return err
	}
	return q.checkTable()
}
