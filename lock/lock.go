// Package lock provides a distributed mutex built on the unified lease
// primitive over the framework cache's AtomicLockStore capability (SET NX
// acquire, owner-checked renew/release). Backends follow the configured cache:
// redis/database give cross-instance mutual exclusion, memory/ristretto are
// single-process only - lock.md.
package lock

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/lease"
)

// ErrNotAcquired is returned by Do/DoContext when another owner holds the lock.
var ErrNotAcquired = lease.ErrNotAcquired

// ErrLost is returned when ownership of the lock was lost before release.
var ErrLost = lease.ErrLost

const (
	defaultOpTimeout = 5 * time.Second
	// lockKeyPrefix namespaces lock keys inside the shared cache keyspace so an
	// ordinary cache key with the same name cannot overwrite or clear a held lock.
	lockKeyPrefix = cache.KeyPrefixLock
)

// Lock is a named mutual-exclusion primitive with a TTL. A fresh owner token
// is generated for every successful Acquire and Renew/Release are bound to
// that acquisition; callers sharing one *Lock across concurrent holders are
// serialized locally (a second Acquire while held returns false).
type Lock struct {
	store cache.AtomicLockStore
	name  string
	ttl   time.Duration
	lease *lease.Lease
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
			l.lease = lease.New(store, lockKeyPrefix+name, ttl, lease.WithOpTimeout(l.operationTimeout()))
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
	if l.store == nil || l.lease == nil {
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

func (l *Lock) operationTimeout() time.Duration {
	if l == nil || l.ttl <= 0 || l.ttl > defaultOpTimeout {
		return defaultOpTimeout
	}
	return l.ttl
}

// Acquire tries to take the lock (SET NX with the configured TTL). It reports
// whether the lock was acquired; false means another owner holds it.
func (l *Lock) Acquire(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	return l.lease.Acquire(ctx)
}

// Renew extends the lock TTL only when the stored owner token still matches
// this Lock's owner. It returns false when the lock expired or was taken over.
// The backend call is bounded by operationTimeout.
func (l *Lock) Renew(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	return l.lease.Renew(ctx)
}

// Release deletes the lock only when the stored owner token still matches this
// Lock's owner, so a stale holder never deletes another owner's lock. Once the
// lock is marked lost no backend delete is attempted and Release reports
// (false, nil). The backend call is bounded by operationTimeout.
func (l *Lock) Release(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	return l.lease.Release(ctx)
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

// DoContext acquires the lock, runs fn with a context canceled when ownership
// is lost (renew returns false or renewal keeps failing until the TTL elapses),
// and releases the lock before returning. If ownership is lost, fn's context is
// canceled and the returned error matches ErrLost (joined with fn's error when
// fn also returns one). If the lock is already held, DoContext returns
// ErrNotAcquired without calling fn.
func (l *Lock) DoContext(ctx context.Context, fn func(context.Context) error) error {
	if fn == nil {
		return errors.New("lock: nil func")
	}
	if err := l.validate(); err != nil {
		return err
	}
	return l.lease.Do(ctx, fn)
}

// FencingToken returns the fencing token assigned to the latest successful
// acquisition (0 before first acquisition). It increases monotonically per
// lease/fencer and is additive to the legacy Lock API.
func (l *Lock) FencingToken() uint64 {
	if l == nil || l.lease == nil {
		return 0
	}
	return l.lease.FencingToken()
}

// Lost reports whether the current acquisition was marked lost.
func (l *Lock) Lost() bool {
	if l == nil || l.lease == nil {
		return false
	}
	return l.lease.Lost()
}

// CheckFencing verifies token is the current lease fencing token and that the
// local lease has not been marked lost.
func (l *Lock) CheckFencing(token uint64) error {
	if l == nil || l.lease == nil {
		return ErrLost
	}
	return l.lease.CheckFencing(token)
}
