package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue/internal/consumers"
)

// redisQueue drives Redis Streams with consumer groups. Retry is implemented
// by framework-side Attempts increment + re-add (queue.md: redis stream retry
// count, or framework increment when the driver lacks it).
const defaultRedisStreamMaxLen int64 = 10000

type redisQueue struct {
	client       *goredis.Client
	stream       string // default stream key
	group        string // default consumer group
	instanceID   string // distinguishes consumers across processes
	retryMax     int
	streamMaxLen int64 // MAXLEN retention per stream (positive)

	inflightMu sync.Mutex
	inflight   map[string]map[string]struct{} // topic -> entry IDs currently being handled locally
	consumers  *consumers.Registry
}

func newRedisQueue(cfg config.QueueConfig, client *goredis.Client) *redisQueue {
	maxLen := cfg.Redis.StreamMaxLen
	if maxLen <= 0 {
		maxLen = defaultRedisStreamMaxLen
	}
	return &redisQueue{
		client:       client,
		stream:       cfg.Redis.Stream,
		group:        cfg.Redis.Group,
		instanceID:   uuid.NewString(),
		retryMax:     cfg.RetryMax,
		streamMaxLen: maxLen,
		inflight:     make(map[string]map[string]struct{}),
		consumers:    consumers.New(),
	}
}

// redisDriver registers the Redis Streams backend, which reuses the framework
// go-redis client.
type redisDriver struct{}

func (redisDriver) Name() string { return "redis" }
func (redisDriver) Open(cfg config.QueueConfig, client *goredis.Client) (Queue, error) {
	if client == nil {
		return nil, errors.New("queue: redis driver requires a redis client")
	}
	return newRedisQueue(cfg, client), nil
}

func (q *redisQueue) Publish(ctx context.Context, topic string, msg *Message, opts ...PublishOption) error {
	if msg == nil {
		return errors.New("queue: redis publish with nil message")
	}
	o := resolvePublishOptions(opts)
	if topic == "" {
		topic = q.stream // match Consume's default stream
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	if o.Delay > 0 {
		return q.publishDelayed(ctx, topic, msg, o.Delay)
	}
	return q.xadd(ctx, topic, msg)
}

func (q *redisQueue) xadd(ctx context.Context, topic string, msg *Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("queue: marshal: %w", err)
	}
	return q.client.XAdd(ctx, &goredis.XAddArgs{
		Stream: topic,
		MaxLen: q.streamMaxLen,
		Values: map[string]interface{}{"data": data},
	}).Err()
}

func (q *redisQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if topic == "" {
		topic = q.stream
	}
	if group == "" {
		group = q.group
	}
	o := resolveConsumeOptions(opts)
	if o.Concurrency < 1 {
		o.Concurrency = 1
	}
	ctx, finish, err := q.consumers.Start(ctx)
	if err != nil {
		return err
	}
	defer finish()

	if err := q.ensureGroup(ctx, topic, group); err != nil {
		return err
	}

	// Delay pump: move due delayed messages into the stream.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.delayPump(ctx, topic)
	}()

	for i := 0; i < o.Concurrency; i++ {
		consumer := q.consumerName(group, i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			q.inflightHeartbeat(ctx, topic, group, consumer)
		}()
		go func() {
			defer wg.Done()
			q.consumeLoop(ctx, topic, group, consumer, handler)
		}()
	}

	<-ctx.Done()
	wg.Wait()
	return ctx.Err()
}

func (q *redisQueue) ensureGroup(ctx context.Context, topic, group string) error {
	// Start at "0" so messages published before the consumer group existed are
	// delivered rather than silently skipped.
	err := q.client.XGroupCreateMkStream(ctx, topic, group, "0").Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("queue: create group %q: %w", group, err)
	}
	return nil
}

func (q *redisQueue) consumeLoop(ctx context.Context, topic, group, consumer string, handler Handler) {
	lastReclaim := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		// Reclaim entries abandoned by crashed consumers (PEL entries left
		// unacked). Runs every 15s with a 30s idle threshold.
		if time.Since(lastReclaim) >= 15*time.Second {
			lastReclaim = time.Now()
			q.reclaimPending(ctx, topic, group, consumer, handler)
		}

		streams, err := q.client.XReadGroup(ctx, &goredis.XReadGroupArgs{
			Group:    group,
			Consumer: consumer,
			Streams:  []string{topic, ">"},
			Count:    10,
			Block:    time.Second,
		}).Result()
		if err != nil {
			if errors.Is(err, goredis.Nil) {
				// Block timeout with no new messages is the normal idle case.
				continue
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			if strings.Contains(err.Error(), "NOGROUP") {
				// Stream/group vanished (e.g. Redis restart). Recreate it and
				// pause briefly so a persistent failure cannot busy-spin.
				if gerr := q.ensureGroup(ctx, topic, group); gerr != nil {
					logger.WithContext(ctx).Warn("queue: redis recreate group failed", zap.String("topic", topic), zap.Error(gerr))
				}
			} else {
				logger.WithContext(ctx).Warn("queue: redis xreadgroup failed", zap.String("topic", topic), zap.Error(err))
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}

		for _, s := range streams {
			// Mark the whole batch before running any handler so a slow first
			// message cannot leave later entries unmarked in the PEL long enough
			// for another loop/instance to XAUTOCLAIM and execute them twice.
			q.handleEntries(ctx, topic, group, s.Messages, handler)
		}
	}
}

// handleEntries claims and processes a batch of stream entries. All entries are
// marked inflight before any handler runs; an entry already inflight in this
// process (for example reclaimed concurrently) is skipped atomically.
func (q *redisQueue) handleEntries(ctx context.Context, topic, group string, entries []goredis.XMessage, handler Handler) {
	if len(entries) == 0 {
		return
	}
	claimed := make([]goredis.XMessage, 0, len(entries))
	for _, entry := range entries {
		if q.claimInflight(topic, entry.ID) {
			claimed = append(claimed, entry)
		}
	}
	for _, entry := range claimed {
		func() {
			defer q.unmarkInflight(topic, entry.ID)
			q.handleEntry(ctx, topic, group, entry, handler)
		}()
	}
}

func (q *redisQueue) handleEntry(ctx context.Context, topic, group string, entry goredis.XMessage, handler Handler) {
	rawVal, ok := entry.Values["data"]
	var data string
	if ok {
		switch v := rawVal.(type) {
		case string:
			data = v
		case []byte:
			data = string(v)
		default:
			ok = false
		}
	}
	if !ok {
		if q.deadLetterRaw(ctx, topic, entry.ID, nil, "missing or invalid data field") {
			q.client.XAck(ctx, topic, group, entry.ID)
		}
		return
	}
	var m Message
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		if q.deadLetterRaw(ctx, topic, entry.ID, []byte(data), "invalid message json") {
			q.client.XAck(ctx, topic, group, entry.ID)
		}
		return
	}
	outcome, _ := Process(ctx, &m, handler, q.retryMax)
	switch outcome {
	case Ack:
		q.client.XAck(ctx, topic, group, entry.ID)
	case Retry:
		m.Attempts++
		if err := q.xadd(ctx, topic, &m); err == nil {
			q.client.XAck(ctx, topic, group, entry.ID)
		}
		// Requeue failed: leave the entry pending for XAUTOCLAIM (at-least-once).
	case DeadLetter:
		if err := q.xadd(ctx, topic+".dlq", &m); err == nil {
			q.client.XAck(ctx, topic, group, entry.ID)
		}
	}
}

// deadLetterRaw wraps an unparseable payload in a Message envelope and stores
// it on <topic>.dlq. It reports whether the dead letter was stored.
func (q *redisQueue) deadLetterRaw(ctx context.Context, topic, id string, body []byte, reason string) bool {
	err := q.xadd(ctx, topic+".dlq", &Message{
		ID:        id,
		Body:      body,
		Headers:   map[string]string{"error": reason},
		Timestamp: time.Now(),
	})
	return err == nil
}

func (q *redisQueue) consumerName(group string, index int) string {
	return fmt.Sprintf("%s-%s-%d", group, q.instanceID, index)
}

func (q *redisQueue) Close() error {
	if q == nil || q.consumers == nil {
		return nil
	}
	// The shared go-redis client is owned by bootstrap; only cancel consumers.
	return q.consumers.Close()
}

// Probe checks the shared Redis connection for /readyz.
func (q *redisQueue) Probe(ctx context.Context) error {
	if q.client == nil {
		return errors.New("queue: redis client unavailable")
	}
	return q.client.Ping(ctx).Err()
}
