package listeners

import (
	"sync"

	"github.com/yekern/axon/event"
)

type binding struct {
	name    string
	handler event.Handler
}

var (
	mu       sync.RWMutex
	bindings []binding
)

// Handle registers a listener for the named event. app/providers.go calls Bind
// to attach all registered listeners to the application dispatcher.
func Handle(name string, h event.Handler) {
	if name == "" || h == nil {
		return
	}
	mu.Lock()
	bindings = append(bindings, binding{name: name, handler: h})
	mu.Unlock()
}

// Bind installs all registered listeners on the dispatcher.
func Bind(d *event.Dispatcher) {
	if d == nil {
		return
	}
	mu.RLock()
	snapshot := append([]binding(nil), bindings...)
	mu.RUnlock()
	for _, b := range snapshot {
		d.On(b.name, b.handler)
	}
}
