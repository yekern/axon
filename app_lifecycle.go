package axon

import (
	"fmt"
	"runtime/debug"
	"sync"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

// appLifecycle owns one Application's close hooks and readiness probes. It is
// intentionally independent from package-level bootstrap compatibility shims so
// two applications can coexist in one process.
type appLifecycle struct {
	mu     sync.Mutex
	hooks  []func()
	probes map[string]func() error
	closed bool
}

func (l *appLifecycle) onClose(fn func()) {
	if l == nil || fn == nil {
		if fn == nil {
			logger.Warn("app: ignoring nil close hook")
		}
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		logger.Warn("app: rejecting close hook registered after Close")
		return
	}
	l.hooks = append(l.hooks, fn)
	l.mu.Unlock()
}

func (l *appLifecycle) registerProbe(name string, fn func() error) {
	if l == nil || name == "" || fn == nil {
		logger.Warn("app: ignoring invalid readiness probe", zap.String("name", name))
		return
	}
	l.mu.Lock()
	if l.probes == nil {
		l.probes = make(map[string]func() error)
	}
	l.probes[name] = fn
	l.mu.Unlock()
}

// close runs hooks in reverse registration order (LIFO) and consumes them. A
// panicking hook is logged and never prevents the remaining hooks from running.
func (l *appLifecycle) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	hooks := l.hooks
	l.hooks = nil
	l.mu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		hook := hooks[i]
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Error("app: close hook panic",
						zap.Any("panic", r), zap.ByteString("stack", debug.Stack()))
				}
			}()
			hook()
		}()
	}
}

// runProbes executes a snapshot of probes, recovering each panic as a failed
// probe so readiness checks cannot crash the HTTP server.
func (l *appLifecycle) runProbes() map[string]error {
	failures := map[string]error{}
	if l == nil {
		return failures
	}
	l.mu.Lock()
	probes := make(map[string]func() error, len(l.probes))
	for name, fn := range l.probes {
		probes[name] = fn
	}
	l.mu.Unlock()
	for name, fn := range probes {
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Error("app: readiness probe panic",
						zap.String("probe", name), zap.Any("panic", r), zap.ByteString("stack", debug.Stack()))
					failures[name] = fmt.Errorf("panic: %v", r)
				}
			}()
			if err := fn(); err != nil {
				failures[name] = err
			}
		}()
	}
	return failures
}

// OnClose registers a cleanup hook owned by this Application. Hooks run in
// reverse registration order on Close, and are consumed after execution. A
// hook registered after Close is rejected with a warning because it could
// never run.
func (a *Application) OnClose(fn func()) {
	if a == nil {
		return
	}
	a.lifecycle.onClose(fn)
}

// RegisterProbe registers a readiness probe owned by this Application.
func (a *Application) RegisterProbe(name string, fn func() error) {
	if a == nil {
		return
	}
	a.lifecycle.registerProbe(name, fn)
}

// RunProbes executes this Application's readiness probes, returning failures
// keyed by probe name. A panicking probe becomes a failure with a panic error.
func (a *Application) RunProbes() map[string]error {
	if a == nil {
		return map[string]error{}
	}
	return a.lifecycle.runProbes()
}

// Close runs this Application's close hooks in reverse registration order.
// Repeated calls are safe: hooks are consumed by the first Close. Closing is
// atomic with OnClose: a concurrent registration either runs exactly once or
// is rejected, never silently left behind.
func (a *Application) Close() {
	if a == nil {
		return
	}
	a.lifecycle.close()
}

// Closed reports whether Close has been called on this Application. Bootstrap
// uses it so package-level compatibility shims never target a closed app.
func (a *Application) Closed() bool {
	if a == nil {
		return true
	}
	return a.lifecycle.isClosed()
}

func (l *appLifecycle) isClosed() bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}
