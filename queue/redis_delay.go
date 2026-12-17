package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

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
