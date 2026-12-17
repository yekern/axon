package event

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/queue"
)

// DefaultPoolSize is the worker count when WithPoolSize is not given.
const DefaultPoolSize = 100

// Dispatcher routes named events to registered handlers. Handlers run inline
// on Emit and on a bounded pool on EmitAsync; every handler is wrapped in a
// recovery middleware so a panic becomes an error instead of crashing.
type Dispatcher struct {
	mu       sync.RWMutex
	handlers map[string][]Handler
	pool     *WorkerPool
	poolSize int
	poolSet  bool
	mw       []Middleware
	registry map[string]func() Event

	q       queue.Queue // optional queue bridge
	topic   string
	onError func(error)
}

// Option configures a Dispatcher.
type Option func(*Dispatcher)

// WithPoolSize sets the worker count (default DefaultPoolSize).
func WithPoolSize(n int) Option {
	return func(d *Dispatcher) { d.poolSize = n; d.poolSet = true }
}

// WithMiddleware prepends middleware (innermost first; recovery is always
// outermost).
func WithMiddleware(mw ...Middleware) Option {
	return func(d *Dispatcher) { d.mw = append(d.mw, mw...) }
}

// WithQueue enables the queue bridge: EmitQueue publishes to topic and
// Consume replays it locally.
func WithQueue(q queue.Queue, topic string) Option {
	return func(d *Dispatcher) { d.q = q; d.topic = topic }
}

// WithErrorHandler replaces the default async error logger.
func WithErrorHandler(fn func(error)) Option {
	return func(d *Dispatcher) { d.onError = fn }
}

// NewDispatcher builds a dispatcher with recovery always applied first.
func NewDispatcher(opts ...Option) *Dispatcher {
	d := &Dispatcher{
		handlers: make(map[string][]Handler),
		registry: make(map[string]func() Event),
		onError:  func(err error) { logger.L().Error("event: async handler error", zap.Error(err)) },
	}
	for _, o := range opts {
		o(d)
	}
	size := DefaultPoolSize
	if d.poolSet {
		size = d.poolSize
	}
	if size < 1 {
		size = 1
	}
	d.pool = newWorkerPool(size)
	return d
}

// SetQueue replaces the queue bridge used by EmitQueue/Consume. Call during
// assembly before the worker starts consuming.
func (d *Dispatcher) SetQueue(q queue.Queue, topic string) {
	d.mu.Lock()
	d.q = q
	d.topic = topic
	d.mu.Unlock()
}

func (d *Dispatcher) queueBridge() (queue.Queue, string) {
	d.mu.RLock()
	q, topic := d.q, d.topic
	d.mu.RUnlock()
	return q, topic
}

// On registers a handler for name. Handlers run in registration order.
func (d *Dispatcher) On(name string, h Handler) {
	d.mu.Lock()
	d.handlers[name] = append(d.handlers[name], h)
	d.mu.Unlock()
}

// Register maps an event name to a constructor used to deserialize bridged
// events (queue bridge). Unknown types at consume time are dead-lettered.
func (d *Dispatcher) Register(name string, ctor func() Event) {
	d.mu.Lock()
	d.registry[name] = ctor
	d.mu.Unlock()
}

// Emit runs handlers synchronously in order, returning the first error.
func (d *Dispatcher) Emit(ctx context.Context, e Event) error {
	if e == nil {
		return fmt.Errorf("event: nil event")
	}
	hs := d.handlersFor(e.Name())
	for _, h := range hs {
		if err := d.chain(h)(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

// EmitAsync dispatches on the worker pool; a handler error is logged, not
// returned (fire-and-forget). Cancellation is detached (values such as trace
// ids are preserved) because the caller's request context is canceled as soon
// as the handler returns, before the worker necessarily runs the job.
func (d *Dispatcher) EmitAsync(ctx context.Context, e Event) {
	if e == nil {
		if d.onError != nil {
			d.onError(errors.New("event: nil event"))
		}
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	if !d.pool.Submit(func() {
		if err := d.Emit(ctx, e); err != nil {
			if d.onError != nil {
				d.onError(err)
			}
		}
	}) {
		err := fmt.Errorf("event: async worker pool saturated; event %q dropped", e.Name())
		if d.onError != nil {
			d.onError(err)
		}
	}
}

// Close stops the worker pool, draining buffered async jobs first.
func (d *Dispatcher) Close() {
	d.pool.Close()
}

func (d *Dispatcher) handlersFor(name string) []Handler {
	d.mu.RLock()
	hs := append([]Handler(nil), d.handlers[name]...)
	d.mu.RUnlock()
	return hs
}

// chain applies middleware innermost-first; recovery is always the outermost.
func (d *Dispatcher) chain(h Handler) Handler {
	chained := h
	for i := len(d.mw) - 1; i >= 0; i-- {
		chained = d.mw[i](chained)
	}
	return recoveryMiddleware(chained)
}

// recoveryMiddleware turns a handler panic into an error with a stack trace and
// records it through the unified logger.
func recoveryMiddleware(h Handler) Handler {
	return func(ctx context.Context, e Event) (err error) {
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				logCtx := ctx
				if logCtx == nil {
					logCtx = context.Background()
				}
				logger.WithContext(logCtx).Error("event: handler panic",
					zap.String("event", e.Name()), zap.Any("panic", r), zap.ByteString("stack", stack))
				err = fmt.Errorf("event: handler panic on %q: %v\n%s", e.Name(), r, stack)
			}
		}()
		return h(ctx, e)
	}
}
