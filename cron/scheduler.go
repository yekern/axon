// Package cron provides scheduled jobs on top of robfig/cron with panic
// recovery, timing logs and an optional distributed lock so multiple instances
// run each job once (cron.md).
package cron

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	robfig "github.com/robfig/cron/v3"
	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/lock"
)

// lockKeyPrefix namespaces cron job locks in the shared cache.
const lockKeyPrefix = "cron:lock:"

// JobOption configures a job registered with Add.
type JobOption func(*jobOptions)

type jobOptions struct {
	timeout time.Duration
}

// WithTimeout bounds a single run's context. Zero (the default) means no
// timeout.
func WithTimeout(d time.Duration) JobOption {
	return func(o *jobOptions) { o.timeout = d }
}

// Scheduler wraps robfig/cron with named jobs, panic recovery, start/finish
// timing logs and an optional distributed lock (lock_ttl > 0).
type Scheduler struct {
	cfg       config.CronConfig
	logger    *zap.Logger
	cron      *robfig.Cron
	lockCache cache.CacheInterface
	lockTTL   time.Duration

	mu    sync.Mutex
	names map[string]struct{}

	leasesMu sync.Mutex
	leases   map[string]*jobLease

	activeMu sync.Mutex
	active   map[string]bool // local in-flight guard per job name

	lifeMu     sync.Mutex // serializes Start/Stop, job context, and running
	running    bool
	generation uint64
	jobCtx     context.Context
	jobCancel  context.CancelFunc
}

// jobLease is a per-job leader lease held across scheduled runs. The holder is
// the only instance allowed to execute the job; the lease is renewed
// continuously until Stop or until ownership is lost. Keeping the lease across
// runs prevents both instances from executing the same tick sequentially when
// a short job finishes before the other instance's slightly skewed timer fires.
type jobLease struct {
	lock   *lock.Lock
	ctx    context.Context
	cancel context.CancelFunc
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
	lost   atomic.Bool
}

func (l *jobLease) renew(s *Scheduler, name string) {
	defer close(l.done)
	interval := s.lockTTL / 3
	if interval < time.Millisecond {
		interval = time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			ok, err := l.lock.Renew(context.Background())
			if err != nil {
				s.logger.Warn("cron: renew lock", zap.String("job", name), zap.Error(err))
				continue
			}
			if !ok {
				l.lost.Store(true)
				// Stop cooperative work immediately; another instance may now
				// own the lease.
				l.cancel()
				s.logger.Warn("cron: lock lost before job finished", zap.String("job", name))
				return
			}
		}
	}
}

func (l *jobLease) shutdown(s *Scheduler, name string) {
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		if !l.lost.Load() {
			if _, err := l.lock.Release(context.Background()); err != nil {
				s.logger.Warn("cron: release lock", zap.String("job", name), zap.Error(err))
			}
		}
		l.cancel()
	})
}

// New builds a scheduler from cfg. A nil logger becomes a no-op logger. The
// cache backs the distributed lock when lock_ttl > 0; backends without
// cache.AtomicLockStore support make Add fail while locks are enabled. An
// empty timezone follows the process timezone (app.timezone, applied by
// bootstrap).
func New(cfg config.CronConfig, logger *zap.Logger, store cache.CacheInterface) *Scheduler {
	if logger == nil {
		logger = zap.NewNop()
	}
	loc := time.Local
	if cfg.Timezone != "" {
		l, err := time.LoadLocation(cfg.Timezone)
		if err != nil {
			logger.Warn("cron: invalid timezone, using local time",
				zap.String("timezone", cfg.Timezone), zap.Error(err))
		} else {
			loc = l
		}
	}
	// SecondOptional accepts both 5-field specs and 6-field specs with seconds,
	// plus descriptors such as @every.
	parser := robfig.NewParser(robfig.SecondOptional | robfig.Minute | robfig.Hour |
		robfig.Dom | robfig.Month | robfig.Dow | robfig.Descriptor)
	s := &Scheduler{
		cfg:    cfg,
		logger: logger,
		cron: robfig.New(
			robfig.WithLocation(loc),
			robfig.WithParser(parser),
			robfig.WithLogger(robfigLogger{logger: logger}),
		),
		names:  make(map[string]struct{}),
		leases: make(map[string]*jobLease),
		active: make(map[string]bool),
	}
	s.jobCtx, s.jobCancel = context.WithCancel(context.Background())
	if cfg.LockTTL > 0 {
		s.lockTTL = time.Duration(cfg.LockTTL) * time.Second
		if _, ok := store.(cache.AtomicLockStore); ok {
			s.lockCache = store
		}
	}
	return s
}

// SetCache replaces the lock backend when the new store supports atomic locks.
// If locks are enabled and the new store lacks atomic lock support, the
// previous lock backend is kept and a warning is logged.
func (s *Scheduler) SetCache(store cache.CacheInterface) {
	if s == nil || s.lockTTL <= 0 {
		return
	}
	if _, ok := store.(cache.AtomicLockStore); ok {
		s.lockCache = store
		return
	}
	if s.logger != nil {
		s.logger.Warn("cron: replacement cache does not support atomic locks; keeping existing lock backend")
	}
}

// Add registers job under a unique name. The spec supports 5-field cron
// expressions, optional-seconds 6-field expressions, and descriptors such as
// @every 1s. The name also scopes the distributed lock.
func (s *Scheduler) Add(spec, name string, job func(ctx context.Context) error, opts ...JobOption) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("cron: job name must not be empty")
	}
	if job == nil {
		return errors.New("cron: job func must not be nil")
	}
	var o jobOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.timeout < 0 {
		return fmt.Errorf("cron: job %q timeout must not be negative", name)
	}
	if s.cfg.Enabled && s.lockTTL > 0 && s.lockCache == nil {
		return errors.New("cron: lock_ttl > 0 requires a cache backend with atomic lock support")
	}

	s.mu.Lock()
	if _, exists := s.names[name]; exists {
		s.mu.Unlock()
		return fmt.Errorf("cron: duplicate job name %q", name)
	}
	s.names[name] = struct{}{}
	s.mu.Unlock()

	if _, err := s.addJob(spec, robfig.FuncJob(func() {
		s.run(name, job, o)
	})); err != nil {
		s.mu.Lock()
		delete(s.names, name)
		s.mu.Unlock()
		return fmt.Errorf("cron: job %q: %w", name, err)
	}
	return nil
}

// addJob calls robfig's AddJob, converting a parser panic into an error. A
// malformed timezone prefix such as "TZ=UTC" (no space or schedule) makes
// robfig's parser slice out of bounds; a bad spec in a provider must fail
// startup cleanly instead of crashing the process.
func (s *Scheduler) addJob(spec string, job robfig.Job) (id robfig.EntryID, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid spec %q: %v", spec, r)
		}
	}()
	return s.cron.AddJob(spec, job)
}

// Start begins the scheduler. It is a no-op when [cron] enabled=false and is
// safe to call more than once.
func (s *Scheduler) Start() {
	if !s.cfg.Enabled {
		s.logger.Info("cron: scheduler disabled (cron.enabled=false)")
		return
	}
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.running {
		return
	}
	if s.jobCtx == nil || s.jobCtx.Err() != nil {
		s.jobCtx, s.jobCancel = context.WithCancel(context.Background())
	}
	s.generation++
	s.cron.Start()
	s.running = true
	s.logger.Info("cron: scheduler started")
}

// Stop stops scheduling new runs and waits for in-flight jobs to finish. It is
// safe to call when never started and more than once.
func (s *Scheduler) Stop() {
	s.lifeMu.Lock()
	if !s.running {
		s.closeLeases()
		s.lifeMu.Unlock()
		return
	}
	// Cancel in-flight job contexts so cooperative jobs stop promptly instead
	// of making shutdown wait for their full natural duration.
	if s.jobCancel != nil {
		s.jobCancel()
	}
	s.generation++
	gen := s.generation
	wait := s.cron.Stop()
	s.running = false
	// Release the lifecycle lock before waiting: in-flight jobs may call
	// Running() (or Start/Stop) and would otherwise deadlock with Stop.
	s.lifeMu.Unlock()
	<-wait.Done()
	s.lifeMu.Lock()
	if s.generation == gen {
		// Release leader leases after in-flight jobs finish so another
		// instance only takes over once the old holder is truly done. If Start
		// ran concurrently, generation advanced and its new leases stay intact.
		s.closeLeases()
		s.logger.Info("cron: scheduler stopped")
	}
	s.lifeMu.Unlock()
}

func (s *Scheduler) closeLeases() {
	s.leasesMu.Lock()
	leases := s.leases
	s.leases = make(map[string]*jobLease)
	s.leasesMu.Unlock()
	for name, l := range leases {
		l.shutdown(s, name)
	}
}

// acquireLease returns this instance's active leader lease for name, acquiring
// it when absent/lost. ok is false when another instance owns the lease.
func (s *Scheduler) acquireLease(name string, base context.Context) (lease *jobLease, ok bool, err error) {
	s.leasesMu.Lock()
	if existing := s.leases[name]; existing != nil && !existing.lost.Load() && existing.ctx.Err() == nil {
		s.leasesMu.Unlock()
		return existing, true, nil
	}
	s.leasesMu.Unlock()

	l := lock.New(s.lockCache, lockKeyPrefix+name, s.lockTTL)
	acquired, err := l.Acquire(base)
	if err != nil || !acquired {
		return nil, false, err
	}
	ctx, cancel := context.WithCancel(base)
	nl := &jobLease{
		lock:   l,
		ctx:    ctx,
		cancel: cancel,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}

	s.leasesMu.Lock()
	if existing := s.leases[name]; existing != nil && !existing.lost.Load() && existing.ctx.Err() == nil {
		s.leasesMu.Unlock()
		// Another goroutine won the race inside this process; discard ours.
		cancel()
		_, _ = l.Release(context.Background())
		return existing, true, nil
	}
	s.leases[name] = nl
	s.leasesMu.Unlock()
	go nl.renew(s, name)
	return nl, true, nil
}

func (s *Scheduler) beginLocalRun(name string) bool {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.active[name] {
		return false
	}
	s.active[name] = true
	return true
}

func (s *Scheduler) endLocalRun(name string) {
	s.activeMu.Lock()
	delete(s.active, name)
	s.activeMu.Unlock()
}

// Running reports whether the scheduler is running.
func (s *Scheduler) Running() bool {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	return s.running
}

// run executes one scheduled invocation with lock handling, panic recovery and
// start/finish timing logs.
func (s *Scheduler) run(name string, job func(context.Context) error, o jobOptions) {
	s.lifeMu.Lock()
	base := s.jobCtx
	s.lifeMu.Unlock()
	if base == nil {
		base = context.Background()
	}

	if !s.beginLocalRun(name) {
		s.logger.Debug("cron: job skipped, previous run still active", zap.String("job", name))
		return
	}
	defer s.endLocalRun(name)
	if s.lockTTL > 0 {
		lease, ok, err := s.acquireLease(name, base)
		if err != nil {
			s.logger.Error("cron: acquire lock", zap.String("job", name), zap.Error(err))
			return
		}
		if !ok {
			s.logger.Debug("cron: job skipped, lock held by another instance", zap.String("job", name))
			return
		}
		base = lease.ctx
	}

	// The job context is cancelled by Stop or by losing the leader lease.
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if o.timeout > 0 {
		ctx, cancel = context.WithTimeout(base, o.timeout)
	} else {
		ctx, cancel = context.WithCancel(base)
	}
	defer cancel()

	start := time.Now()
	s.logger.Info("cron: job start", zap.String("job", name))
	err := runJob(ctx, job)
	elapsed := time.Since(start)
	if err != nil {
		s.logger.Error("cron: job failed",
			zap.String("job", name), zap.Duration("duration", elapsed), zap.Error(err))
		return
	}
	s.logger.Info("cron: job finished", zap.String("job", name), zap.Duration("duration", elapsed))
}

// runJob invokes the job with panic recovery; a panic becomes an error carrying
// the stack so it follows the normal failure log instead of crashing the
// process.
func runJob(ctx context.Context, job func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cron: panic: %v\n%s", r, debug.Stack())
		}
	}()
	return job(ctx)
}

// robfigLogger adapts zap to robfig's logger interface, routing its internal
// schedule diagnostics to Debug so the framework logger stays the single sink.
type robfigLogger struct{ logger *zap.Logger }

func (l robfigLogger) Info(msg string, keysAndValues ...any) {
	l.logger.Debug("cron: "+msg, kvFields(keysAndValues)...)
}

func (l robfigLogger) Error(err error, msg string, keysAndValues ...any) {
	fields := append([]zap.Field{zap.Error(err)}, kvFields(keysAndValues)...)
	l.logger.Error("cron: "+msg, fields...)
}

func kvFields(kv []any) []zap.Field {
	fields := make([]zap.Field, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		fields = append(fields, zap.Any(fmt.Sprint(kv[i]), kv[i+1]))
	}
	return fields
}
