// Package lock provides a distributed mutex on top of the framework cache's
// AtomicLockStore capability (SET NX acquire, owner-checked Lua renew/release).
// Backends follow the configured gocache: redis gives cross-instance mutual
// exclusion, memory/ristretto are single-process only - lock.md.
package lock

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/crypt"
)

// ErrNotAcquired is returned by Do when another owner holds the lock.
var ErrNotAcquired = errors.New("lock: lock not acquired")

// ErrLost is returned by Do when ownership of the lock was lost before release.
var ErrLost = errors.New("lock: ownership lost before release")

const (
	ownerBytes       = 16
	defaultOpTimeout = 5 * time.Second
)

// lockKeyPrefix namespaces lock keys inside the shared cache keyspace so an
// ordinary cache key with the same name cannot overwrite or clear a held lock.
const lockKeyPrefix = cache.KeyPrefixLock

// Lock is a named mutual-exclusion primitive with a TTL. A fresh owner token
// is generated for every successful Acquire and Renew/Release are bound to
// that acquisition; callers sharing one *Lock across concurrent holders are
// serialized locally (a second Acquire while held returns false).
type Lock struct {
	mu    sync.Mutex
	store cache.AtomicLockStore
	name  string
	ttl   time.Duration
	held  bool
	owner string
	lost  bool
}

// New builds a lock for name with ttl. The cache backend must implement
// cache.AtomicLockStore (all built-in backends do); otherwise Acquire/Do return
// an error. Validation errors surface on Acquire/Renew/Release/Do because New
// follows the contract's error-free signature.
func New(c cache.CacheInterface, name string, ttl time.Duration) *Lock {
	l := &Lock{name: name, ttl: ttl}
	if !isNil(c) {
		if store, ok := c.(cache.AtomicLockStore); ok && !isNil(store) {
			l.store = store
		}
	}
	return l
}

// isNil reports whether v is nil, including a typed-nil pointer stored in an
// interface (e.g. a custom driver returning (*myCache)(nil)).
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

func (l *Lock) validate() error {
	if l == nil {
		return errors.New("lock: nil lock")
	}
	if l.store == nil {
		return errors.New("lock: cache backend does not support atomic lock operations")
	}
	if l.name == "" {
		return errors.New("lock: empty name")
	}
	if l.ttl <= 0 {
		return errors.New("lock: ttl must be positive")
	}
	return nil
}

// Acquire tries to take the lock (SET NX with the configured TTL). It reports
// whether the lock was acquired; false means another owner holds it.
func (l *Lock) Acquire(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		// Refuse re-acquire on the same instance while an acquisition is still
		// active locally: a stale holder must not silently take ownership of a
		// later acquisition's token.
		return false, nil
	}
	owner, err := crypt.Random(ownerBytes)
	if err != nil {
		return false, fmt.Errorf("lock: owner token: %w", err)
	}
	ok, err := l.store.SetNX(ctx, lockKeyPrefix+l.name, owner, l.ttl)
	if err != nil || !ok {
		return ok, err
	}
	l.owner = owner
	l.held = true
	l.lost = false
	return true, nil
}

// operationTimeout bounds a single Renew/Release backend call. It never
// exceeds the lock TTL (a call slower than the TTL can no longer extend or
// safely release the lease) and is capped at 5s for long TTLs.
func (l *Lock) operationTimeout() time.Duration {
	if l == nil || l.ttl <= 0 || l.ttl > defaultOpTimeout {
		return defaultOpTimeout
	}
	return l.ttl
}

// boundedContext returns a child context bounded by operationTimeout while
// preserving the caller's cancellation/deadline when it is earlier.
func (l *Lock) boundedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, l.operationTimeout())
}

// Renew extends the lock TTL only when the stored owner token still matches
// this Lock's owner. It returns false when the lock expired or was taken over.
// The backend call is bounded by operationTimeout.
func (l *Lock) Renew(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	ctx, cancel := l.boundedContext(ctx)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held || l.lost {
		return false, nil
	}
	ok, err := l.store.CompareAndRenew(ctx, lockKeyPrefix+l.name, l.owner, l.ttl)
	if err == nil && !ok {
		l.lost = true
	}
	return ok, err
}

// Release deletes the lock only when the stored owner token still matches this
// Lock's owner, so a stale holder never deletes another owner's lock. Once the
// lock is marked lost no backend delete is attempted (a new owner may already
// hold the key) and Release reports (false, nil). The backend call is bounded
// by operationTimeout.
func (l *Lock) Release(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	ctx, cancel := l.boundedContext(ctx)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return false, nil
	}
	if l.lost {
		l.held = false
		l.owner = ""
		return false, nil
	}
	ok, err := l.store.CompareAndDelete(ctx, lockKeyPrefix+l.name, l.owner)
	if err == nil {
		// Even a failed compare (lost ownership) ends this local acquisition,
		// allowing a later Acquire to rotate to a fresh token.
		if !ok {
			l.lost = true
		}
		l.held = false
		l.owner = ""
	}
	return ok, err
}

// markLost records that ownership is no longer safe to renew/release. It only
// affects the active acquisition; a later Acquire resets it.
func (l *Lock) markLost() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.held {
		l.lost = true
	}
	l.mu.Unlock()
}

// clearHeld ends the local acquisition without touching the backend.
func (l *Lock) clearHeld() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.held = false
	l.owner = ""
	l.mu.Unlock()
}

// Do acquires the lock, runs fn while a background heartbeat renews the lock,
// and always releases it before returning (also when fn panics). When fn
// succeeds but Release fails, the release error is returned; otherwise fn's
// error takes precedence. If the lock is already held, Do returns
// ErrNotAcquired without calling fn.
//
// Do keeps the legacy func() error signature: fn receives no context and
// cannot be canceled when ownership is lost or renewal fails, so it is only
// suitable for short critical sections. Prefer DoContext for anything that can
// outlive ttl/3 or block on downstream I/O.
func (l *Lock) Do(ctx context.Context, fn func() error) error {
	if fn == nil {
		return errors.New("lock: nil func")
	}
	return l.DoContext(ctx, func(context.Context) error { return fn() })
}

// DoContext acquires the lock, runs fn with a context that is canceled when
// ownership is lost (renew returns false or renewal keeps failing until the
// TTL elapses), and releases the lock before returning. The backend renew and
// release calls use bounded contexts. If ownership is lost, fn's context is
// canceled and the returned error matches ErrLost (joined with fn's error when
// fn also returns one). When fn succeeds but release fails, the release error
// is returned; otherwise fn's error takes precedence unless ownership was
// already lost. If the lock is already held, DoContext returns ErrNotAcquired
// without calling fn.
func (l *Lock) DoContext(ctx context.Context, fn func(context.Context) error) (err error) {
	if fn == nil {
		return errors.New("lock: nil func")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ok, err := l.Acquire(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotAcquired
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	hb := l.startRenew(runCtx, cancel)
	defer func() {
		hb.stopAndWait()
		if hb.lost.Load() {
			// Ownership was lost and the heartbeat already canceled runCtx.
			// Never issue a backend delete once lost.
			l.markLost()
			l.clearHeld()
			if err == nil {
				err = ErrLost
			} else if !errors.Is(err, ErrLost) {
				err = errors.Join(ErrLost, err)
			}
			return
		}
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), l.operationTimeout())
		ok, rerr := l.Release(relCtx)
		relCancel()
		if rerr != nil {
			if err == nil {
				err = rerr
			}
			return
		}
		if !ok && err == nil {
			err = ErrLost
		}
	}()
	return fn(runCtx)
}

type renewHeartbeat struct {
	stop chan struct{}
	done chan struct{}
	once sync.Once
	lost atomic.Bool
}

func (hb *renewHeartbeat) stopAndWait() {
	hb.once.Do(func() {
		close(hb.stop)
		<-hb.done
	})
}

// startRenew runs a heartbeat at ttl/3 that renews the lock with bounded
// backend calls. Renew returning false marks ownership lost immediately;
// renew errors are retried, but failing for a full TTL also marks ownership
// lost. On loss the heartbeat cancels fn's context and exits; stopAndWait
// waits for the goroutine to finish.
func (l *Lock) startRenew(ctx context.Context, cancel context.CancelFunc) *renewHeartbeat {
	interval := l.ttl / 3
	if interval <= 0 {
		interval = l.ttl / 2
	}
	if interval <= 0 {
		interval = l.ttl
	}
	if interval <= 0 {
		interval = time.Millisecond
	}
	hb := &renewHeartbeat{stop: make(chan struct{}), done: make(chan struct{})}
	base := context.WithoutCancel(ctx)
	go func() {
		defer close(hb.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		lastRenew := time.Now()
		for {
			select {
			case <-hb.stop:
				return
			case <-ticker.C:
				select {
				case <-hb.stop:
					return
				default:
				}
				renewCtx, renewCancel := context.WithTimeout(base, l.operationTimeout())
				ok, err := l.Renew(renewCtx)
				renewCancel()
				if err == nil {
					if ok {
						lastRenew = time.Now()
						continue
					}
					l.markLost()
					hb.lost.Store(true)
					cancel()
					return
				}
				if time.Since(lastRenew) >= l.ttl {
					l.markLost()
					hb.lost.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return hb
}
