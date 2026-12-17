package event

import (
	"runtime/debug"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/logger"
)

// submitWait bounds how long Submit blocks when the buffer is full. Bounded
// so a handler calling EmitAsync reentrantly cannot deadlock its own worker.
const submitWait = 100 * time.Millisecond

// WorkerPool is a bounded set of goroutines that drain a buffered job channel,
// replacing ad-hoc `go func()` so async emission stays backpressured instead
// of unbounded.
type WorkerPool struct {
	jobs   chan func()
	done   chan struct{}
	wg     sync.WaitGroup
	mu     sync.RWMutex
	closed bool
}

func newWorkerPool(size int) *WorkerPool {
	if size < 1 {
		size = 1
	}
	p := &WorkerPool{jobs: make(chan func(), size), done: make(chan struct{})}
	for range size {
		p.wg.Add(1)
		go p.run()
	}
	return p
}

func (p *WorkerPool) run() {
	defer p.wg.Done()
	exec := func(fn func()) {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("event: worker pool job panic",
					zap.Any("panic", r), zap.ByteString("stack", debug.Stack()))
			}
		}()
		fn()
	}
	for {
		select {
		case fn := <-p.jobs:
			exec(fn)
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
		}
	}
}

// Submit enqueues a job, waiting briefly for buffer space when full
// (backpressure with a bound so reentrant submits cannot deadlock). It reports
// whether the job was accepted; after Close it returns false.
func (p *WorkerPool) Submit(fn func()) bool {
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return false
	}
	timer := time.NewTimer(submitWait)
	defer timer.Stop()
	select {
	case p.jobs <- fn:
		p.mu.RUnlock()
		return true
	case <-p.done:
		p.mu.RUnlock()
		return false
	case <-timer.C:
		p.mu.RUnlock()
		return false
	}
}

// Close stops accepting jobs, drains buffered jobs, and waits for workers to
// exit. Safe to call more than once.
func (p *WorkerPool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.done)
	p.mu.Unlock()
	p.wg.Wait()
}
