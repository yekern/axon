package queue

import (
	"context"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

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
