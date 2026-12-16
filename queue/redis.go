package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
	go q.delayPump(ctx, topic)

	for i := 0; i < o.Concurrency; i++ {
		go q.consumeLoop(ctx, topic, group, i, handler)
	}

	<-ctx.Done()
	return ctx.Err()
}

func (q *redisQueue) ensureGroup(ctx context.Context, topic, group string) error {
	err := q.client.XGroupCreateMkStream(ctx, topic, group, "$").Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("queue: create group %q: %w", group, err)
	}
	return nil
}

func (q *redisQueue) consumeLoop(ctx context.Context, topic, group string, idx int, handler Handler) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		streams, err := q.client.XReadGroup(ctx, &goredis.XReadGroupArgs{
			Group:    group,
			Consumer: fmt.Sprintf("%s-consumer-%d", group, idx),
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
				var m Message
				if err := json.Unmarshal([]byte(entry.Values["data"].(string)), &m); err != nil {
					// Poisoned/unreadable entry: dead-letter it rather than loop.
					q.client.XAck(ctx, topic, group, entry.ID)
					continue
				}
				outcome, _ := Process(ctx, &m, handler, q.retryMax)
				switch outcome {
				case Ack:
					q.client.XAck(ctx, topic, group, entry.ID)
				case Retry:
					m.Attempts++
					_ = q.xadd(ctx, topic, &m)
					q.client.XAck(ctx, topic, group, entry.ID)
				case DeadLetter:
					_ = q.xadd(ctx, topic+".dlq", &m)
					q.client.XAck(ctx, topic, group, entry.ID)
				}
			}
		}
	}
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
			var m Message
			if err := json.Unmarshal([]byte(member), &m); err != nil {
				q.client.ZRem(ctx, delayKey(topic), member)
				continue
			}
			_ = q.xadd(ctx, topic, &m)
			q.client.ZRem(ctx, delayKey(topic), member)
		}
	}
}

func (q *redisQueue) Close() error {
	return nil // shares the framework go-redis client; no separate pool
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
