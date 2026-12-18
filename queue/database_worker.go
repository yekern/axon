package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/yekern/axon/lease"
	"github.com/yekern/axon/logger"
)

func (q *databaseQueue) Consume(ctx context.Context, topic, _ string, handler Handler, opts ...ConsumeOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if handler == nil {
		return errors.New("queue: database consumer handler is nil")
	}
	runCtx, finish, err := q.consumers.Start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if err := q.checkTable(); err != nil {
		return err
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	ctx, cancel := context.WithCancel(runCtx)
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

func (q *databaseQueue) finishTimeoutDuration() time.Duration {
	if q != nil && q.finishTimeout > 0 {
		return q.finishTimeout
	}
	return defaultFinishTimeout
}

func (q *databaseQueue) finishContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := q.finishTimeoutDuration()
	if ctx == nil {
		return context.WithTimeout(context.Background(), timeout)
	}
	if ctx.Err() != nil {
		return context.WithTimeout(context.WithoutCancel(ctx), timeout)
	}
	return context.WithTimeout(ctx, timeout)
}

func outcomeName(outcome Outcome) string {
	switch outcome {
	case Ack:
		return "ack"
	case Retry:
		return "retry"
	case DeadLetter:
		return "dead_letter"
	default:
		return "unknown"
	}
}

func (q *databaseQueue) finish(ctx context.Context, id uint64, token string, epoch uint64, topic string, msg *Message, outcome Outcome) (err error) {
	finCtx, cancel := q.finishContext(ctx)
	defer cancel()
	defer func() {
		if err == nil {
			return
		}
		ctxErr := finCtx.Err()
		if ctxErr == nil {
			return
		}
		if !errors.Is(err, ctxErr) {
			// Some GORM paths stringify callback errors without preserving the
			// unwrap chain; keep the typed context error available to callers.
			err = fmt.Errorf("%w: %w", err, ctxErr)
		}
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			logger.WithContext(finCtx).Error("queue: database finish timed out",
				zap.String("topic", topic),
				zap.String("outcome", outcomeName(outcome)),
				zap.Error(err))
		}
	}()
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
