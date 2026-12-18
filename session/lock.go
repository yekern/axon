package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/lease"
)

var (
	errSessionLockTimeout = errors.New("session: lock timeout")
	errSessionLockLost    = errors.New("session: distributed lock lost")
)

// sessionLock is a refcounted per-session mutex; the map entry is removed once
// no goroutine holds or waits on it.
type sessionLock struct {
	token chan struct{}
	refs  int
}

// sessionLockHandle carries the critical-section context for a held session
// lock. The context is canceled when the request context is canceled or when
// the distributed lease heartbeat reports ownership loss. Callers use
// LockLost to distinguish lease loss from a late request cancellation.
type sessionLockHandle struct {
	ctx        context.Context
	unlockFn   func() error
	lockLostFn func() error
}

func (h *sessionLockHandle) Context() context.Context {
	if h == nil || h.ctx == nil {
		return context.Background()
	}
	return h.ctx
}

func (h *sessionLockHandle) LockLost() error {
	if h == nil || h.lockLostFn == nil {
		return nil
	}
	return h.lockLostFn()
}

func (h *sessionLockHandle) Unlock() error {
	if h == nil || h.unlockFn == nil {
		return nil
	}
	return h.unlockFn()
}

type distributedLockHandle struct {
	unlock   func() error
	lockLost func() error
}

// lockSession serializes a session's read-merge-write across goroutines (local
// lock) and, when the cache supports AtomicLockStore, across instances sharing
// the backend (SET NX + owner-checked renewed lease + owner-checked release).
// The returned unlock function reports renewal loss and release failures so
// callers never silently continue after losing the cross-instance lock.
func (m *Manager) lockSession(id string) (func() error, error) {
	h, err := m.lockSessionContext(context.Background(), id)
	if err != nil {
		return nil, err
	}
	return h.Unlock, nil
}

func (m *Manager) lockSessionContext(parent context.Context, id string) (*sessionLockHandle, error) {
	if parent == nil {
		parent = context.Background()
	}
	unlockLocal, err := m.lockForContext(parent, id)
	if err != nil {
		return nil, err
	}
	critCtx, cancelCrit := context.WithCancel(parent)
	dist, err := m.lockDistributedContext(parent, id, cancelCrit)
	if err != nil {
		cancelCrit()
		unlockLocal()
		return nil, err
	}
	var once sync.Once
	unlockFn := func() error {
		var result error
		once.Do(func() {
			result = dist.unlock()
			cancelCrit()
			unlockLocal()
		})
		return result
	}
	return &sessionLockHandle{
		ctx:        critCtx,
		unlockFn:   unlockFn,
		lockLostFn: dist.lockLost,
	}, nil
}

func (m *Manager) effectiveLockTTL() time.Duration {
	if m != nil && m.lockTTL > 0 {
		return m.lockTTL
	}
	return sessionLockTTL
}

func (m *Manager) effectiveLockWait() time.Duration {
	if m != nil && m.lockWait > 0 {
		return m.lockWait
	}
	return sessionLockWait
}

func (m *Manager) effectiveLockOpTimeout() time.Duration {
	d := sessionLockOpTimeout
	if m != nil && m.lockOpTimeout > 0 {
		d = m.lockOpTimeout
	}
	if ttl := m.effectiveLockTTL(); ttl > 0 && d > ttl {
		d = ttl
	}
	return d
}

func (m *Manager) lockRenewInterval() time.Duration {
	interval := m.effectiveLockTTL() / 3
	if interval < time.Millisecond {
		return time.Millisecond
	}
	return interval
}

// lockDistributed acquires the cache-backed lease for id when the backend
// implements AtomicLockStore. It returns an internal unlock function and a
// lock-loss probe; backends without the capability fall back to the local
// per-session mutex only. Acquisition, heartbeat renewals and release all use
// bounded contexts.
func (m *Manager) lockDistributed(id string) (func() error, error) {
	h, err := m.lockDistributedContext(context.Background(), id, nil)
	if err != nil {
		return nil, err
	}
	return h.unlock, nil
}

func (m *Manager) lockDistributedContext(parent context.Context, id string, onLostCancel context.CancelFunc) (*distributedLockHandle, error) {
	noop := &distributedLockHandle{
		unlock:   func() error { return nil },
		lockLost: func() error { return nil },
	}
	if m == nil || m.store == nil || id == "" {
		return noop, nil
	}
	if parent == nil {
		parent = context.Background()
	}
	ls, ok := m.store.(cache.AtomicLockStore)
	if !ok {
		return noop, nil
	}
	key := sessionLockPrefix + id
	ttl := m.effectiveLockTTL()
	wait := m.effectiveLockWait()
	l := lease.New(ls, key, ttl, lease.WithOpTimeout(m.effectiveLockOpTimeout()))
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	for {
		acquired, err := l.Acquire(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				if parent.Err() != nil {
					return nil, parent.Err()
				}
				return nil, errSessionLockTimeout
			}
			return nil, fmt.Errorf("session: lock: %w", err)
		}
		if acquired {
			break
		}
		if ctx.Err() != nil {
			if parent.Err() != nil {
				return nil, parent.Err()
			}
			return nil, errSessionLockTimeout
		}
		timer := time.NewTimer(sessionLockRetryPeriod)
		select {
		case <-ctx.Done():
			timer.Stop()
			if parent.Err() != nil {
				return nil, parent.Err()
			}
			return nil, errSessionLockTimeout
		case <-timer.C:
		}
	}
	hb := l.StartHeartbeat(context.WithoutCancel(parent), lease.HeartbeatHooks{
		OnLost: func(error) {
			if onLostCancel != nil {
				onLostCancel()
			}
		},
	})
	lockLost := func() error {
		if lostErr := hb.Err(); lostErr != nil || l.Lost() {
			if lostErr == nil {
				lostErr = lease.ErrLost
			}
			return fmt.Errorf("%w: %v", errSessionLockLost, lostErr)
		}
		return nil
	}
	var once sync.Once
	unlock := func() error {
		var result error
		once.Do(func() {
			hb.Stop()
			if lost := lockLost(); lost != nil {
				result = lost
				return
			}
			// Release must still clean up the distributed key after the
			// request context is canceled (client disconnect/deadline).
			relCtx, relCancel := context.WithTimeout(context.WithoutCancel(parent), m.effectiveLockOpTimeout())
			ok, err := l.Release(relCtx)
			relCancel()
			if err != nil {
				result = fmt.Errorf("session: unlock: %w", err)
				return
			}
			if !ok {
				result = fmt.Errorf("%w: %v", errSessionLockLost, lease.ErrLost)
			}
		})
		return result
	}
	return &distributedLockHandle{unlock: unlock, lockLost: lockLost}, nil
}

// lockFor acquires the per-session local mutex and returns its unlock function.
func (m *Manager) lockFor(id string) func() {
	unlock, _ := m.lockForContext(context.Background(), id)
	return unlock
}

func (m *Manager) lockForContext(parent context.Context, id string) (func(), error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*sessionLock)
	}
	l := m.locks[id]
	if l == nil {
		l = &sessionLock{token: make(chan struct{}, 1)}
		l.token <- struct{}{}
		m.locks[id] = l
	}
	l.refs++
	m.mu.Unlock()

	select {
	case <-l.token:
		var once sync.Once
		return func() {
			once.Do(func() {
				l.token <- struct{}{}
				m.releaseLock(id, l)
			})
		}, nil
	case <-parent.Done():
		m.releaseLock(id, l)
		return nil, parent.Err()
	}
}

func (m *Manager) releaseLock(id string, l *sessionLock) {
	m.mu.Lock()
	l.refs--
	if l.refs == 0 {
		delete(m.locks, id)
	}
	m.mu.Unlock()
}
