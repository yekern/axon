package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue/internal/consumers"
)

const (
	defaultQueueTable        = "queue_jobs"
	defaultPoll              = 100 * time.Millisecond
	queueLease               = 30 * time.Second
	defaultRenewFailLimit    = 2
	defaultRenewTimeoutLimit = 5 * time.Second
	defaultFinishTimeout     = 2 * time.Second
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
	finishTimeout  time.Duration
	// updateLease is a narrow seam used by tests to inject SQL failures or
	// ownership loss without swapping the whole DB; nil uses GORM directly.
	updateLease func(ctx context.Context, id uint64, token string, until time.Time) (int64, error)
	consumers   *consumers.Registry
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
		consumers:      consumers.New(),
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

func (q *databaseQueue) Close() error {
	if q == nil || q.consumers == nil {
		return nil
	}
	return q.consumers.Close()
}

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
