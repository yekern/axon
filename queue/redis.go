package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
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

// Delayed messages are stored as a ZSET of unique tokens (score = due time)
// plus a HASH of token -> message JSON. Publishing uses one Lua script and the
// pump moves due entries into the stream with another atomic Lua script
// (XADD + HDEL + ZREM), so identical payloads never collapse in the ZSET and a
// process crash cannot lose a message between removing it from the delay set
// and adding it to the stream.
var delayPublishScript = goredis.NewScript(`
redis.call('HSET', KEYS[2], ARGV[2], ARGV[3])
redis.call('ZADD', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

var delayMoveScript = goredis.NewScript(`
local due = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1], 'LIMIT', 0, ARGV[2])
local moved = 0
local maxlen = ARGV[3]
for i = 1, #due do
    local token = due[i]
    local payload = redis.call('HGET', KEYS[2], token)
    if payload then
        if maxlen and maxlen ~= "" then
            redis.call('XADD', KEYS[3], 'MAXLEN', maxlen, '*', 'data', payload)
        else
            redis.call('XADD', KEYS[3], '*', 'data', payload)
        end
        moved = moved + 1
    end
    redis.call('HDEL', KEYS[2], token)
    redis.call('ZREM', KEYS[1], token)
end
return moved
`)

func (q *redisQueue) publishDelayed(ctx context.Context, topic string, msg *Message, delay time.Duration) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("queue: marshal: %w", err)
	}
	// Include a unique token so two identical delayed messages remain distinct
	// ZSET members (ZADD would otherwise merge them and lose one).
	score := strconv.FormatInt(time.Now().Add(delay).UnixNano(), 10)
	token := uuid.NewString()
	if err := delayPublishScript.Run(ctx, q.client,
		[]string{delayKey(topic), delayPayloadKey(topic)}, score, token, string(data)).Err(); err != nil {
		return fmt.Errorf("queue: schedule delayed: %w", err)
	}
	return nil
}

func delayKey(topic string) string        { return topic + ":delay" }
func delayPayloadKey(topic string) string { return topic + ":delay:data" }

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

// reclaimPending claims stream entries idle longer than 30s and processes
// them like normal deliveries, so a consumer crash never strands messages.
// handleEntries atomically skips entries already inflight in this process.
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
	q.handleEntries(ctx, topic, group, msgs, handler)
}

// inflightHeartbeat renews the visibility timeout of entries currently being
// handled locally so XAUTOCLAIM from another loop/process does not steal a
// long-running message (default reclaim idle threshold is 30s).
func (q *redisQueue) inflightHeartbeat(ctx context.Context, topic, group, consumer string) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ids := q.inflightIDs(topic)
			const batch = 100
			for i := 0; i < len(ids); i += batch {
				end := i + batch
				if end > len(ids) {
					end = len(ids)
				}
				_ = q.client.XClaimJustID(ctx, &goredis.XClaimArgs{
					Stream:   topic,
					Group:    group,
					Consumer: consumer,
					MinIdle:  0,
					Messages: ids[i:end],
				}).Err()
			}
		}
	}
}

func (q *redisQueue) markInflight(topic, id string) {
	q.claimInflight(topic, id)
}

// claimInflight marks id inflight and reports whether this caller claimed it.
// It is atomic so two local loops cannot process the same entry concurrently.
func (q *redisQueue) claimInflight(topic, id string) bool {
	if id == "" {
		return false
	}
	q.inflightMu.Lock()
	defer q.inflightMu.Unlock()
	set := q.inflight[topic]
	if set == nil {
		set = make(map[string]struct{})
		q.inflight[topic] = set
	}
	if _, exists := set[id]; exists {
		return false
	}
	set[id] = struct{}{}
	return true
}

func (q *redisQueue) unmarkInflight(topic, id string) {
	q.inflightMu.Lock()
	if set := q.inflight[topic]; set != nil {
		delete(set, id)
	}
	q.inflightMu.Unlock()
}

func (q *redisQueue) isInflight(topic, id string) bool {
	q.inflightMu.Lock()
	_, ok := q.inflight[topic][id]
	q.inflightMu.Unlock()
	return ok
}

func (q *redisQueue) inflightIDs(topic string) []string {
	q.inflightMu.Lock()
	defer q.inflightMu.Unlock()
	set := q.inflight[topic]
	if len(set) == 0 {
		return nil
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	return ids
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
	const batch = 100
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := strconv.FormatInt(time.Now().UnixNano(), 10)
		maxLen := strconv.FormatInt(q.streamMaxLen, 10)
		for {
			moved, err := delayMoveScript.Run(ctx, q.client,
				[]string{delayKey(topic), delayPayloadKey(topic), topic}, now, batch, maxLen).Int64()
			if err != nil {
				if ctx.Err() == nil {
					logger.WithContext(ctx).Warn("queue: redis delay move failed", zap.Error(err))
				}
				break
			}
			if moved < batch {
				break
			}
		}
	}
}

func (q *redisQueue) consumerName(group string, index int) string {
	return fmt.Sprintf("%s-%s-%d", group, q.instanceID, index)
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
