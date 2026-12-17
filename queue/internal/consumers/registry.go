// Package consumers tracks active queue consumers so Queue.Close can cancel
// them and wait for cooperative shutdown within a bounded timeout. It must not
// import the public queue facade.
package consumers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// DefaultCloseWait bounds how long Queue.Close waits for cooperative
	// consumers after canceling their contexts.
	DefaultCloseWait = time.Second
)

// ErrClosed is returned when Consume is started after Close.
var ErrClosed = errors.New("queue: consumer registry closed")

type handle struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Registry tracks active Consume calls. Zero-value Registry is not supported;
// use New or NewWithTimeout.
type Registry struct {
	mu          sync.Mutex
	closed      bool
	next        uint64
	active      map[uint64]*handle
	waitTimeout time.Duration
}

// New returns a registry with DefaultCloseWait.
func New() *Registry {
	return NewWithTimeout(DefaultCloseWait)
}

// NewWithTimeout returns a registry with a custom bounded close wait.
func NewWithTimeout(timeout time.Duration) *Registry {
	if timeout <= 0 {
		timeout = DefaultCloseWait
	}
	return &Registry{
		active:      make(map[uint64]*handle),
		waitTimeout: timeout,
	}
}

// Start derives a cancellable context from parent and registers it as an
// active consumer. The returned finish function must be called by Consume when
// all consumer goroutines have exited; it cancels the context, unregisters the
// consumer, and signals Close waiters.
func (r *Registry) Start(parent context.Context) (context.Context, func(), error) {
	if r == nil {
		return nil, nil, errors.New("queue: nil consumer registry")
	}
	if parent == nil {
		parent = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, ErrClosed
	}
	ctx, cancel := context.WithCancel(parent)
	id := r.next
	r.next++
	h := &handle{cancel: cancel, done: make(chan struct{})}
	r.active[id] = h
	r.mu.Unlock()

	var once sync.Once
	finish := func() {
		once.Do(func() {
			cancel()
			r.mu.Lock()
			delete(r.active, id)
			r.mu.Unlock()
			close(h.done)
		})
	}
	return ctx, finish, nil
}

// Close rejects new consumers, cancels all active consumers, and waits up to
// the registry timeout for them to finish. A handler that ignores cancellation
// cannot block Close indefinitely; an error is returned after the bound.
func (r *Registry) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	r.closed = true
	pending := make([]*handle, 0, len(r.active))
	for _, h := range r.active {
		pending = append(pending, h)
	}
	r.mu.Unlock()

	for _, h := range pending {
		h.cancel()
	}
	if len(pending) == 0 {
		return nil
	}
	deadline := time.Now().Add(r.waitTimeout)
	for _, h := range pending {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("queue: close timed out waiting for active consumers")
		}
		timer := time.NewTimer(remaining)
		select {
		case <-h.done:
			timer.Stop()
		case <-timer.C:
			return fmt.Errorf("queue: close timed out waiting for active consumers")
		}
	}
	return nil
}
