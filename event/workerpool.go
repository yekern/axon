package event

import (
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

// submitWait bounds how long Submit blocks when the buffer is full. Bounded
// so a handler calling EmitAsync reentrantly cannot deadlock its own worker.
const submitWait = 100 * time.Millisecond

// poolCloseTimeout bounds how long Close waits for a blocked handler before
// returning and logging the unfinished job count.
const poolCloseTimeout = 2 * time.Second

// workerIdleTimeout is how long an idle worker waits before exiting. Workers
// are started lazily on Submit (up to the configured pool size), so an idle
// Dispatcher keeps zero pool goroutines; after a burst the workers exit again.
const workerIdleTimeout = 250 * time.Millisecond

// WorkerPool is a bounded set of goroutines that drain a buffered job channel,
// replacing ad-hoc `go func()` so async emission stays backpressured instead
// of unbounded. Workers are created lazily on demand (up to size) and exit
// after workerIdleTimeout without jobs.
type WorkerPool struct {
	jobs        chan func()
	done        chan struct{}
	exited      chan struct{}
	size        int
	idleTimeout time.Duration

	mu     sync.RWMutex // guards send-vs-Close ordering
	closed atomic.Bool

	stateMu sync.Mutex // guards workers counter + spawn/exit decision
	workers int

	pending atomic.Int64 // accepted jobs not yet completed
}

func newWorkerPool(size int) *WorkerPool {
	if size < 1 {
		size = 1
	}
	return &WorkerPool{
		jobs:        make(chan func(), size),
		done:        make(chan struct{}),
		exited:      make(chan struct{}),
		size:        size,
		idleTimeout: workerIdleTimeout,
	}
}

func (p *WorkerPool) run() {
	counted := true
	defer func() {
		if counted {
			p.releaseWorker()
		}
	}()
	exec := func(fn func()) {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("event: worker pool job panic",
					zap.Any("panic", r), zap.ByteString("stack", debug.Stack()))
			}
			p.pending.Add(-1)
		}()
		if fn != nil {
			fn()
		}
	}
	idle := p.idleTimeout
	if idle <= 0 {
		idle = workerIdleTimeout
	}
	timer := time.NewTimer(idle)
	defer timer.Stop()
	resetIdle := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(idle)
	}
	for {
		select {
		case fn := <-p.jobs:
			exec(fn)
			resetIdle()
		case <-p.done:
			// Drain jobs buffered before Close, then exit.
			for {
				select {
				case fn := <-p.jobs:
					exec(fn)
				default:
					return
				}
			}
		case <-timer.C:
			// Only exit while holding stateMu: Submit holds stateMu while
			// enqueueing (and may start workers), so a job cannot slip past
			// the idle-exit check into an unserved queue.
			p.stateMu.Lock()
			if len(p.jobs) == 0 {
				p.workers--
				counted = false
				p.maybeCloseExitedLocked()
				p.stateMu.Unlock()
				return
			}
			p.stateMu.Unlock()
			resetIdle()
		}
	}
}

func (p *WorkerPool) releaseWorker() {
	p.stateMu.Lock()
	p.workers--
	p.maybeCloseExitedLocked()
	p.stateMu.Unlock()
}

func (p *WorkerPool) maybeCloseExitedLocked() {
	if !p.closed.Load() || p.workers != 0 {
		return
	}
	select {
	case <-p.exited:
	default:
		close(p.exited)
	}
}

// Submit enqueues a job, waiting briefly for buffer space when full
// (backpressure with a bound so reentrant submits cannot deadlock). It reports
// whether the job was accepted; after Close it returns false.
func (p *WorkerPool) Submit(fn func()) bool {
	p.mu.RLock()
	if p.closed.Load() {
		p.mu.RUnlock()
		return false
	}
	// Keep stateMu held across the send so an idle worker cannot decrement
	// the worker count and exit while this submit still believes a worker is
	// available. Workers never need stateMu while executing a job.
	p.stateMu.Lock()
	if p.workers < p.size {
		p.workers++
		go p.run()
	}
	timer := time.NewTimer(submitWait)
	p.pending.Add(1)
	select {
	case p.jobs <- fn:
		timer.Stop()
		p.stateMu.Unlock()
		p.mu.RUnlock()
		return true
	case <-p.done:
		timer.Stop()
		p.pending.Add(-1)
		p.stateMu.Unlock()
		p.mu.RUnlock()
		return false
	case <-timer.C:
		p.pending.Add(-1)
		p.stateMu.Unlock()
		p.mu.RUnlock()
		return false
	}
}

// Close stops accepting jobs, drains buffered jobs, and waits up to
// poolCloseTimeout for workers to exit. Cooperative jobs still drain fully;
// a blocked handler logs the unfinished job count and Close returns at the
// bounded boundary while workers keep draining once the handler returns.
// Safe to call more than once.
func (p *WorkerPool) Close() {
	p.mu.Lock()
	if p.closed.Load() {
		p.mu.Unlock()
		return
	}
	p.closed.Store(true)
	close(p.done)
	p.mu.Unlock()

	p.stateMu.Lock()
	p.maybeCloseExitedLocked()
	p.stateMu.Unlock()

	timer := time.NewTimer(poolCloseTimeout)
	defer timer.Stop()
	select {
	case <-p.exited:
		return
	case <-timer.C:
		select {
		case <-p.exited:
			return
		default:
		}
		p.logCloseTimeout()
	}
}

func (p *WorkerPool) logCloseTimeout() {
	p.stateMu.Lock()
	workers := p.workers
	p.stateMu.Unlock()
	logger.Warn("event: worker pool close timed out; unfinished jobs remain",
		zap.Int64("unfinished", p.pending.Load()),
		zap.Int("queued", len(p.jobs)),
		zap.Int("workers", workers),
		zap.Duration("timeout", poolCloseTimeout))
}
