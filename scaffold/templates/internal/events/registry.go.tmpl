package events

import (
	"sync"

	"github.com/yekern/axon/event"
)

var (
	mu           sync.RWMutex
	constructors = map[string]func() event.Event{}
)

// Register maps an event type to a constructor. The queue bridge uses it to
// deserialize events published via EventDispatcher.EmitQueue.
func Register(name string, ctor func() event.Event) {
	if name == "" || ctor == nil {
		return
	}
	mu.Lock()
	constructors[name] = ctor
	mu.Unlock()
}

// Bind installs all registered event constructors on the dispatcher.
func Bind(d *event.Dispatcher) {
	if d == nil {
		return
	}
	mu.RLock()
	snapshot := make(map[string]func() event.Event, len(constructors))
	for name, ctor := range constructors {
		snapshot[name] = ctor
	}
	mu.RUnlock()
	for name, ctor := range snapshot {
		d.Register(name, ctor)
	}
}
