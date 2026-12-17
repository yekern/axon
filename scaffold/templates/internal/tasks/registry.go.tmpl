package tasks

import (
	"sync"

	"github.com/yekern/axon/cron"
)

var (
	mu      sync.RWMutex
	entries []func(*cron.Scheduler) error
)

// Register adds a scheduler registration function. app/providers.go applies
// all entries to app.Cron() during bootstrap.
func Register(fn func(*cron.Scheduler) error) {
	if fn == nil {
		return
	}
	mu.Lock()
	entries = append(entries, fn)
	mu.Unlock()
}

// Apply registers every task on the scheduler.
func Apply(s *cron.Scheduler) error {
	if s == nil {
		return nil
	}
	mu.RLock()
	snapshot := append([]func(*cron.Scheduler) error(nil), entries...)
	mu.RUnlock()
	for _, fn := range snapshot {
		if err := fn(s); err != nil {
			return err
		}
	}
	return nil
}
