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
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/crypt"
)

// ErrNotAcquired is returned by Do when another owner holds the lock.
var ErrNotAcquired = errors.New("lock: lock not acquired")

// ErrLost is returned by Do when ownership of the lock was lost before release.
var ErrLost = errors.New("lock: ownership lost before release")

const ownerBytes = 16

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
	return true, nil
}

// Renew extends the lock TTL only when the stored owner token still matches
// this Lock's owner. It returns false when the lock expired or was taken over.
func (l *Lock) Renew(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return false, nil
	}
	return l.store.CompareAndRenew(ctx, lockKeyPrefix+l.name, l.owner, l.ttl)
}

// Release deletes the lock only when the stored owner token still matches this
// Lock's owner, so a stale holder never deletes another owner's lock.
func (l *Lock) Release(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.held {
		return false, nil
	}
	ok, err := l.store.CompareAndDelete(ctx, lockKeyPrefix+l.name, l.owner)
	if err == nil {
		// Even a failed compare (lost ownership) ends this local acquisition,
		// allowing a later Acquire to rotate to a fresh token.
		l.held = false
		l.owner = ""
	}
	return ok, err
}

// Do acquires the lock, runs fn while a background heartbeat renews the lock,
// and always releases it before returning (also when fn panics). When fn
// succeeds but Release fails, the release error is returned; otherwise fn's
// error takes precedence. If the lock is already held, Do returns
// ErrNotAcquired without calling fn.
func (l *Lock) Do(ctx context.Context, fn func() error) (err error) {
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
	stopRenew := l.startRenew(ctx)
	defer func() {
		stopRenew()
		ok, rerr := l.Release(context.WithoutCancel(ctx))
		if err == nil {
			switch {
			case rerr != nil:
				err = rerr
			case !ok:
				err = ErrLost
			}
		}
	}()
	return fn()
}

// startRenew runs a heartbeat at ttl/3 until the returned stop function is
// called (and has waited for the goroutine to exit). Renew failures are
// retried on the next tick; losing ownership stops the heartbeat.
func (l *Lock) startRenew(ctx context.Context) func() {
	interval := l.ttl / 3
	if interval <= 0 {
		interval = l.ttl / 2
	}
	if interval <= 0 {
		interval = l.ttl
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		renewCtx := context.WithoutCancel(ctx)
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if ok, err := l.Renew(renewCtx); err == nil && !ok {
					return // ownership lost; no point renewing
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
		})
	}
}
