package jobs

import (
	"sort"
	"sync"

	"github.com/yekern/axon/queue"
)

var (
	mu       sync.RWMutex
	handlers = map[string]queue.Handler{}
)

// Register maps a queue topic to its handler. The starter worker command
// consumes every registered topic.
func Register(topic string, h queue.Handler) {
	if topic == "" || h == nil {
		return
	}
	mu.Lock()
	handlers[topic] = h
	mu.Unlock()
}

// Snapshot returns a copy of registered topic -> handler mappings.
func Snapshot() map[string]queue.Handler {
	mu.RLock()
	out := make(map[string]queue.Handler, len(handlers))
	for topic, h := range handlers {
		out[topic] = h
	}
	mu.RUnlock()
	return out
}

// Topics returns the registered topics in sorted order.
func Topics() []string {
	mu.RLock()
	out := make([]string, 0, len(handlers))
	for topic := range handlers {
		out = append(out, topic)
	}
	mu.RUnlock()
	sort.Strings(out)
	return out
}
