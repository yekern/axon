// Package lease provides a reusable distributed lease primitive: an owner
// token with a TTL, bounded renew/release operations, a heartbeat that cancels
// on ownership loss, and an optional monotonically increasing fencing token.
// It is the shared core behind lock, cron leader leases, session locks and
// database queue job leases.
package lease

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrLost reports that ownership of a lease was lost (expired, taken over,
	// or the heartbeat failed for a full TTL / configured failure threshold).
	ErrLost = errors.New("lease: ownership lost")
	// ErrNotAcquired reports that another owner holds the lease.
	ErrNotAcquired = errors.New("lease: lease not acquired")
	// ErrInvalid reports invalid lease construction or fencing token state.
	ErrInvalid = errors.New("lease: invalid lease")
)

const (
	defaultOpTimeout = 5 * time.Second
	ownerBytes       = 16
)

// Store is the atomic lock backend surface required by a Lease. It matches
// cache.AtomicLockStore so framework cache backends can be passed directly.
type Store interface {
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	CompareAndDelete(ctx context.Context, key, value string) (bool, error)
}

// Fencer assigns monotonically increasing fencing tokens. For distributed
// fencing the implementation must use shared durable storage (for example a
// database sequence or Redis INCR); the default is a process-local monotonic
// counter suitable for single-process use and tests.
type Fencer interface {
	NextFence(ctx context.Context, key string) (uint64, error)
}

// FencerFunc adapts a function to Fencer.
type FencerFunc func(ctx context.Context, key string) (uint64, error)

func (f FencerFunc) NextFence(ctx context.Context, key string) (uint64, error) {
	return f(ctx, key)
}

var defaultFence atomic.Uint64

func defaultNextFence(context.Context, string) (uint64, error) {
	return defaultFence.Add(1), nil
}

type options struct {
	opTimeout time.Duration
	fencer    Fencer
}

// Option configures a Lease.
type Option func(*options)

// WithOpTimeout bounds each renew/release backend call. Zero uses the default
// min(ttl, 5s).
func WithOpTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.opTimeout = d
		}
	}
}

// WithFencer installs a custom monotonic fencing token source.
func WithFencer(f Fencer) Option {
	return func(o *options) { o.fencer = f }
}

// Lease is one named distributed lease. A fresh owner token is generated on
// every successful Acquire; Renew/Release validate that token against the
// backend. Callers sharing one *Lease are serialized locally.
type Lease struct {
	mu        sync.Mutex
	store     Store
	key       string
	ttl       time.Duration
	opTimeout time.Duration
	fencer    Fencer

	owner   string
	fencing uint64
	held    bool
	lost    bool
}

// New builds a lease over store for key with ttl. Validation errors surface on
// Acquire/Renew/Release/Do so constructors can follow the framework's
// error-free signature convention.
func New(store Store, key string, ttl time.Duration, opts ...Option) *Lease {
	o := options{fencer: FencerFunc(defaultNextFence)}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return &Lease{
		store:     store,
		key:       key,
		ttl:       ttl,
		opTimeout: o.opTimeout,
		fencer:    o.fencer,
	}
}

func (l *Lease) validate() error {
	if l == nil {
		return fmt.Errorf("%w: nil lease", ErrInvalid)
	}
	if l.store == nil {
		return fmt.Errorf("%w: nil store", ErrInvalid)
	}
	if l.key == "" {
		return fmt.Errorf("%w: empty key", ErrInvalid)
	}
	if l.ttl <= 0 {
		return fmt.Errorf("%w: ttl must be positive", ErrInvalid)
	}
	return nil
}

// Key returns the backend key.
func (l *Lease) Key() string { return l.key }

// TTL returns the lease TTL.
func (l *Lease) TTL() time.Duration { return l.ttl }

// RenewInterval returns the heartbeat interval derived from TTL.
func (l *Lease) RenewInterval() time.Duration {
	return renewIntervalFor(l.ttl)
}

// OpTimeout returns the bounded backend-call timeout.
func (l *Lease) OpTimeout() time.Duration { return l.effectiveOpTimeout() }

func (l *Lease) effectiveOpTimeout() time.Duration {
	if l != nil && l.opTimeout > 0 {
		return l.opTimeout
	}
	if l != nil && l.ttl > 0 && l.ttl < defaultOpTimeout {
		return l.ttl
	}
	return defaultOpTimeout
}

func renewIntervalFor(ttl time.Duration) time.Duration {
	interval := ttl / 3
	if interval <= 0 {
		interval = ttl / 2
	}
	if interval <= 0 {
		interval = ttl
	}
	if interval < time.Millisecond {
		interval = time.Millisecond
	}
	return interval
}

func (l *Lease) boundedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, l.effectiveOpTimeout())
}

// Acquire tries to take the lease. false with nil error means another owner
// currently holds it. A fresh owner token and fencing token are assigned on
// success.
func (l *Lease) Acquire(ctx context.Context) (bool, error) {
	if err := l.validate(); err != nil {
		return false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		return false, nil
	}
	var raw [ownerBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return false, fmt.Errorf("lease: owner token: %w", err)
	}
	owner := hex.EncodeToString(raw[:])
	ok, err := l.store.SetNX(ctx, l.key, owner, l.ttl)
	if err != nil || !ok {
		return ok, err
	}
	fence, ferr := l.nextFencing(ctx)
	if ferr != nil {
		relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.effectiveOpTimeout())
		_, _ = l.store.CompareAndDelete(relCtx, l.key, owner)
		cancel()
		return false, ferr
	}
	l.owner = owner
	l.fencing = fence
	l.held = true
	l.lost = false
	return true, nil
}

func (l *Lease) nextFencing(ctx context.Context) (uint64, error) {
	f := l.fencer
	if f == nil {
		f = FencerFunc(defaultNextFence)
	}
	fence, err := f.NextFence(ctx, l.key)
	if err != nil {
		return 0, fmt.Errorf("lease: fencing token: %w", err)
	}
	if fence == 0 || fence <= l.fencing {
		return 0, fmt.Errorf("%w: fencing token must strictly increase (got %d after %d)", ErrInvalid, fence, l.fencing)
	}
	return fence, nil
}

// Renew extends the backend TTL when the stored owner token still matches.
// false means ownership was lost (and marks the local lease lost). Backend
// calls are bounded by OpTimeout.
func (l *Lease) Renew(ctx context.Context) (bool, error) {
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
	ok, err := l.store.CompareAndRenew(ctx, l.key, l.owner, l.ttl)
	if err == nil && !ok {
		l.lost = true
	}
	return ok, err
}

// Release removes the backend key only when the stored owner token still
// matches. Once lost, no backend delete is attempted and (false, nil) is
// returned. Backend calls are bounded by OpTimeout.
func (l *Lease) Release(ctx context.Context) (bool, error) {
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
	ok, err := l.store.CompareAndDelete(ctx, l.key, l.owner)
	if err != nil || !ok {
		// A backend error leaves the remote key state unknown, but the local
		// acquisition must still end. Keeping held=true here would make every
		// later Acquire on this reusable Lease/Store return ErrNotAcquired.
		l.lost = true
	}
	l.held = false
	l.owner = ""
	return ok, err
}

// MarkLost marks the active acquisition lost so later renew/release calls do
// not touch the backend.
func (l *Lease) MarkLost() {
	if l == nil {
		return
	}
	l.markLost()
}

func (l *Lease) markLost() {
	l.mu.Lock()
	if l.held {
		l.lost = true
	}
	l.mu.Unlock()
}

func (l *Lease) clearHeld() {
	l.mu.Lock()
	l.held = false
	l.owner = ""
	l.mu.Unlock()
}

// Held reports whether this Lease currently tracks an acquisition (which may
// already be lost remotely until Renew/Release/Heartbeat observes it).
func (l *Lease) Held() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

// Lost reports whether the current acquisition was marked lost.
func (l *Lease) Lost() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost
}

// Token returns the current acquisition's owner token.
func (l *Lease) Token() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.owner
}

// FencingToken returns the fencing token assigned to the latest successful
// acquisition (0 before the first acquisition).
func (l *Lease) FencingToken() uint64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fencing
}

// CheckFencing verifies that token is this lease's current fencing token and
// that the lease is still held and not locally lost. Distributed stores must
// still persist and enforce the fencing token/epoch on every write; this check
// covers in-process stale-owner use.
func (l *Lease) CheckFencing(token uint64) error {
	if l == nil {
		return ErrLost
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if token == 0 || token != l.fencing || !l.held || l.lost {
		return ErrLost
	}
	return nil
}

// Do acquires the lease, runs fn with a context canceled when ownership is
// lost, and releases the lease before returning (including on panic). It
// returns ErrLost when ownership was lost; fn's error is joined with ErrLost
// for heartbeat loss and otherwise takes precedence. If another owner holds
// the lease, Do returns ErrNotAcquired without calling fn.
func (l *Lease) Do(ctx context.Context, fn func(context.Context) error) (err error) {
	if fn == nil {
		return errors.New("lease: nil func")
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
	hb := l.StartHeartbeat(runCtx, HeartbeatHooks{
		OnLost: func(error) { cancel() },
	})
	defer func() {
		hb.Stop()
		if lostErr := hb.Err(); lostErr != nil || l.Lost() {
			if lostErr == nil {
				lostErr = ErrLost
			}
			l.markLost()
			l.clearHeld()
			if err == nil {
				err = lostErr
			} else if !errors.Is(err, ErrLost) {
				err = errors.Join(ErrLost, err)
			}
			return
		}
		relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), l.effectiveOpTimeout())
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

// HeartbeatHooks receives notification of lease loss and transient renew errors.
type HeartbeatHooks struct {
	OnLost       func(error)
	OnRenewError func(error)
}

// HeartbeatConfig configures a standalone heartbeat over a Renew callback.
// MaxFailures > 0 marks the lease lost after that many consecutive renew
// errors; otherwise loss occurs after renew errors persist for a full TTL.
type HeartbeatConfig struct {
	TTL          time.Duration
	Interval     time.Duration
	OpTimeout    time.Duration
	MaxFailures  int
	Renew        func(context.Context) (bool, error)
	OnLost       func(error)
	OnRenewError func(error)
}

// Heartbeat is a running renew loop. Stop is idempotent; Err reports the loss
// cause (nil while healthy), Lost reports whether ownership was lost.
type Heartbeat struct {
	stop chan struct{}
	done chan struct{}
	once sync.Once
	lost atomic.Bool

	mu      sync.Mutex
	lostErr error
}

func (h *Heartbeat) recordLost(err error) {
	if err == nil {
		err = ErrLost
	}
	h.mu.Lock()
	if h.lostErr == nil {
		h.lostErr = err
	}
	h.mu.Unlock()
	h.lost.Store(true)
}

// Lost reports whether the heartbeat detected loss.
func (h *Heartbeat) Lost() bool { return h != nil && h.lost.Load() }

// Err returns the loss cause, or nil if the heartbeat has not detected loss.
func (h *Heartbeat) Err() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lostErr
}

// Stop stops the heartbeat and waits for its goroutine to exit. Safe to call
// repeatedly.
func (h *Heartbeat) Stop() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		close(h.stop)
		<-h.done
	})
}

// StartHeartbeat starts a generic renew loop. The renew callback is invoked
// with a bounded context; Stop waits for the loop to exit.
func StartHeartbeat(parent context.Context, cfg HeartbeatConfig) *Heartbeat {
	h := &Heartbeat{stop: make(chan struct{}), done: make(chan struct{})}
	if cfg.Renew == nil {
		close(h.done)
		return h
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		close(h.done)
		return h
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = renewIntervalFor(ttl)
	}
	opTimeout := cfg.OpTimeout
	if opTimeout <= 0 {
		opTimeout = defaultOpTimeout
		if ttl < opTimeout {
			opTimeout = ttl
		}
	}
	if opTimeout < time.Millisecond {
		opTimeout = time.Millisecond
	}
	base := context.Background()
	if parent != nil {
		base = context.WithoutCancel(parent)
	}
	renew := cfg.Renew
	fail := func(err error) {
		h.recordLost(err)
		if cfg.OnLost != nil {
			cfg.OnLost(err)
		}
	}
	go func() {
		defer close(h.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		lastRenew := time.Now()
		failures := 0
		for {
			select {
			case <-h.stop:
				return
			case <-ticker.C:
				select {
				case <-h.stop:
					return
				default:
				}
				ctx, cancel := context.WithTimeout(base, opTimeout)
				ok, err := renew(ctx)
				cancel()
				if err == nil {
					if ok {
						lastRenew = time.Now()
						failures = 0
						continue
					}
					fail(fmt.Errorf("%w: renew reported ownership lost", ErrLost))
					return
				}
				failures++
				if cfg.OnRenewError != nil {
					cfg.OnRenewError(err)
				}
				var lostErr error
				if cfg.MaxFailures > 0 {
					if failures >= cfg.MaxFailures {
						lostErr = fmt.Errorf("%w: renew failed %d consecutive times: %w", ErrLost, failures, err)
					}
				} else if time.Since(lastRenew) >= ttl {
					lostErr = fmt.Errorf("%w: renew failed for full TTL: %w", ErrLost, err)
				}
				if lostErr != nil {
					fail(lostErr)
					return
				}
			}
		}
	}()
	return h
}

// StartHeartbeat starts a heartbeat that renews this Lease and marks it lost on
// the same ownership-loss rules as Do.
func (l *Lease) StartHeartbeat(parent context.Context, hooks HeartbeatHooks) *Heartbeat {
	if l == nil {
		return StartHeartbeat(parent, HeartbeatConfig{})
	}
	return StartHeartbeat(parent, HeartbeatConfig{
		TTL:       l.ttl,
		Interval:  l.RenewInterval(),
		OpTimeout: l.effectiveOpTimeout(),
		Renew: func(ctx context.Context) (bool, error) {
			return l.Renew(ctx)
		},
		OnLost: func(err error) {
			l.markLost()
			if hooks.OnLost != nil {
				hooks.OnLost(err)
			}
		},
		OnRenewError: hooks.OnRenewError,
	})
}
