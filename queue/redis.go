package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/config"
)

// redisQueue drives Redis Streams with consumer groups. Retry is implemented
// by framework-side Attempts increment + re-add (queue.md: redis stream retry
// count, or framework increment when the driver lacks it).
type redisQueue struct {
	client   *goredis.Client
	stream   string // default stream key
	group    string // default consumer group
	retryMax int
}

func newRedisQueue(cfg config.QueueConfig, client *goredis.Client) *redisQueue {
	return &redisQueue{
		client:   client,
		stream:   cfg.Redis.Stream,
		group:    cfg.Redis.Group,
		retryMax: cfg.RetryMax,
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
	o := resolvePublishOptions(opts)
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
		Values: map[string]interface{}{"data": data},
	}).Err()
}

// publishDelayed stores the message in a sorted set keyed by due time; the
// delay pump (started in Consume) moves due messages into the stream.
func (q *redisQueue) publishDelayed(ctx context.Context, topic string, msg *Message, delay time.Duration) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("queue: marshal: %w", err)
	}
	return q.client.ZAdd(ctx, delayKey(topic), goredis.Z{
		Score:  float64(time.Now().Add(delay).UnixNano()),
		Member: data,
	}).Err()
}

func delayKey(topic string) string { return topic + ":delay" }

func (q *redisQueue) Consume(ctx context.Context, topic, group string, handler Handler, opts ...ConsumeOption) error {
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

	if err := q.ensureGroup(ctx, topic, group); err != nil {
		return err
	}

	// Delay pump: move due delayed messages into the stream.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		q.delayPump(ctx, topic)
	}()

	for i := 0; i < o.Concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			q.consumeLoop(ctx, topic, group, idx, handler)
		}(i)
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

func (q *redisQueue) consumeLoop(ctx context.Context, topic, group string, idx int, handler Handler) {
	consumer := fmt.Sprintf("%s-consumer-%d", group, idx)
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
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			continue
		}

		for _, s := range streams {
			for _, entry := range s.Messages {
				q.handleEntry(ctx, topic, group, entry, handler)
			}
		}
	}
}

// reclaimPending claims stream entries idle longer than 30s and processes
// them like normal deliveries, so a consumer crash never strands messages.
func (q *redisQueue) reclaimPending(ctx context.Context, topic, group, consumer string, handler Handler) {
	msgs, _, err := q.client.XAutoClaim(ctx, &goredis.XAutoClaimArgs{
		Stream:   topic,
		Group:    group,
		Consumer: consumer,
		MinIdle:  30 * time.Second,
		Start:    "0-0",
		Count:    10,
	}).Result()
	if err != nil {
		return
	}
	for _, entry := range msgs {
		q.handleEntry(ctx, topic, group, entry, handler)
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

func (q *redisQueue) delayPump(ctx context.Context, topic string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := float64(time.Now().UnixNano())
		due, err := q.client.ZRangeByScore(ctx, delayKey(topic), &goredis.ZRangeBy{
			Min: "0", Max: fmt.Sprintf("%.0f", now),
		}).Result()
		if err != nil || len(due) == 0 {
			continue
		}
		for _, member := range due {
			// ZREM is the atomic claim: only the pump that removed the member
			// promotes it, so concurrent instances cannot duplicate the message.
			removed, err := q.client.ZRem(ctx, delayKey(topic), member).Result()
			if err != nil || removed == 0 {
				continue
			}
			var m Message
			if err := json.Unmarshal([]byte(member), &m); err != nil {
				q.deadLetterRaw(ctx, topic, "", []byte(member), "invalid delayed payload")
				continue
			}
			if err := q.xadd(ctx, topic, &m); err != nil {
				// Restore the delayed entry for a later attempt instead of losing it.
				_ = q.client.ZAdd(ctx, delayKey(topic), goredis.Z{
					Score:  float64(time.Now().Add(time.Second).UnixNano()),
					Member: member,
				}).Err()
			}
		}
	}
}

func (q *redisQueue) Close() error {
	return nil // shares the framework go-redis client; no separate pool
}

// Probe checks the shared Redis connection for /readyz.
func (q *redisQueue) Probe(ctx context.Context) error {
	if q.client == nil {
		return errors.New("queue: redis client unavailable")
	}
	return q.client.Ping(ctx).Err()
}

func resolvePublishOptions(opts []PublishOption) PublishOptions {
	var o PublishOptions
	for _, apply := range opts {
		apply(&o)
	}
	return o
}

func resolveConsumeOptions(opts []ConsumeOption) ConsumeOptions {
	var o ConsumeOptions
	for _, apply := range opts {
		apply(&o)
	}
	return o
}
