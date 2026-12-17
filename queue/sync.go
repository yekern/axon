package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/queue/internal/consumers"
)

// syncQueue executes handlers synchronously inside Publish instead of storing
// messages in a queue. It is intended for development/tests (like Laravel's
// sync driver): messages are not durable, WithDelay is unsupported, and a
// Publish fails if no consumer has registered for the topic yet.
type syncQueue struct {
	mu        sync.Mutex
	subs      map[string][]*syncSubscriber
	consumers *consumers.Registry
}

type syncSubscriber struct {
	handler Handler
}

type syncDriver struct{}

func (syncDriver) Name() string { return "sync" }
func (syncDriver) Open(_ config.QueueConfig, _ *goredis.Client) (Queue, error) {
	return newSyncQueue(), nil
}

func newSyncQueue() *syncQueue {
	return &syncQueue{
		subs:      make(map[string][]*syncSubscriber),
		consumers: consumers.New(),
	}
}

func (q *syncQueue) Consume(ctx context.Context, topic, _ string, handler Handler, _ ...ConsumeOption) error {
	if handler == nil {
		return errors.New("queue: sync consumer handler is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, finish, err := q.consumers.Start(ctx)
	if err != nil {
		return err
	}
	defer finish()
	sub := &syncSubscriber{handler: handler}
	q.mu.Lock()
	q.subs[topic] = append(q.subs[topic], sub)
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		subs := q.subs[topic]
		for i, s := range subs {
			if s == sub {
				q.subs[topic] = append(subs[:i], subs[i+1:]...)
				break
			}
		}
		if len(q.subs[topic]) == 0 {
			delete(q.subs, topic)
		}
		q.mu.Unlock()
	}()
	<-ctx.Done()
	return ctx.Err()
}

func (q *syncQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	o := resolvePublishOptions(opts)
	if o.Delay > 0 {
		return ErrUnsupported
	}
	if msg == nil {
		return errors.New("queue: sync publish with nil message")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	q.mu.Lock()
	subs := append([]*syncSubscriber(nil), q.subs[topic]...)
	q.mu.Unlock()
	if len(subs) == 0 {
		return fmt.Errorf("queue: sync driver has no consumer for topic %q", topic)
	}
	var errs []error
	for _, sub := range subs {
		// Process recovers handler panics into errors; errors are returned to
		// the publisher immediately (no queueing/retry in sync mode).
		if _, err := Process(ctx, msg, sub.handler, 0); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (q *syncQueue) Close() error {
	if q == nil || q.consumers == nil {
		return nil
	}
	return q.consumers.Close()
}

// Probe always succeeds (in-process sync driver).
func (q *syncQueue) Probe(context.Context) error { return nil }
