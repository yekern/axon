// Package cron provides scheduled jobs on top of robfig/cron with panic
// recovery, timing logs and an optional distributed lock so multiple instances
// run each job once (cron.md).
package cron

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	robfig "github.com/robfig/cron/v3"
	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	leasepkg "github.com/yekern/axon/lease"
)

const (
	// lockKeyPrefix namespaces cron job locks in the shared cache.
	lockKeyPrefix     = "cron:lock:"
	maxLeaseOpTimeout = 5 * time.Second
	// stopDrainTimeout bounds Stop's wait; leases are retained until jobs exit.
	stopDrainTimeout = 2 * time.Second
)

type schedulerState uint8

const (
	schedulerStopped schedulerState = iota
	schedulerRunning
	schedulerStopping
)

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
	location  *time.Location
	lockCache cache.CacheInterface
	lockTTL   time.Duration

	mu    sync.Mutex
	names map[string]struct{}

	leasesMu sync.Mutex
	leases   map[string]*jobLease

	activeMu   sync.Mutex
	active     map[string]bool // local in-flight guard per job name
	activeRuns int
	activeZero chan struct{} // open while activeRuns > 0; closed when it drops to 0

	jobGoroutinesMu sync.Mutex
	jobGoroutines   map[uint64]int // active job goroutine IDs (self-Stop detection)

	lifeMu       sync.Mutex // serializes Start/Stop, job context, and lifecycle state
	state        schedulerState
	generation   uint64
	jobCtx       context.Context
	jobCancel    context.CancelFunc
	stopDone     chan struct{} // closed when the active drain finishes
	stopDeadline time.Time     // bounded wait deadline for the active drain
}

// jobLease is a per-job leader lease held across scheduled runs. The holder is
// the only instance allowed to execute the job; the unified lease heartbeat
// renews continuously until Stop or ownership loss. Keeping the lease across
// runs prevents both instances from executing the same tick sequentially when
// a short job finishes before the other instance's slightly skewed timer fires.
type jobLease struct {
	lease     *leasepkg.Lease
	heartbeat *leasepkg.Heartbeat
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
	lost      atomic.Bool
}

func (s *Scheduler) leaseOpTimeout() time.Duration {
	if s.lockTTL <= 0 || s.lockTTL > maxLeaseOpTimeout {
		return maxLeaseOpTimeout
	}
	return s.lockTTL
}

func (l *jobLease) shutdown(s *Scheduler, name string) {
	l.once.Do(func() {
		if l.heartbeat != nil {
			l.heartbeat.Stop()
		}
		lost := l.lost.Load() || l.lease.Lost() || (l.heartbeat != nil && l.heartbeat.Lost())
		if lost {
			l.lost.Store(true)
			l.cancel()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.leaseOpTimeout())
		ok, err := l.lease.Release(ctx)
		cancel()
		if err != nil {
			s.logger.Warn("cron: release lock", zap.String("job", name), zap.Error(err))
		} else if !ok {
			l.lost.Store(true)
			s.logger.Warn("cron: lock already lost before release", zap.String("job", name))
		}
		l.cancel()
	})
}

// New builds a scheduler from cfg using the process timezone as the fallback
// when cron.timezone is empty. Prefer NewWithLocation when an Application
// location is available.
func New(cfg config.CronConfig, logger *zap.Logger, store cache.CacheInterface) *Scheduler {
	return NewWithLocation(cfg, logger, store, nil)
}

// NewWithLocation builds a scheduler from cfg. A non-empty cron.timezone always
// wins; an empty cron.timezone inherits fallbackLoc (bootstrap passes
// Application.Location()), and nil fallbackLoc preserves the legacy
// time.Local compatibility behavior. A nil logger becomes a no-op logger.
func NewWithLocation(cfg config.CronConfig, logger *zap.Logger, store cache.CacheInterface, fallbackLoc *time.Location) *Scheduler {
	if logger == nil {
		logger = zap.NewNop()
	}
	loc := fallbackLoc
	if loc == nil {
		loc = time.Local
	}
	if cfg.Timezone != "" {
		l, err := time.LoadLocation(cfg.Timezone)
		if err != nil {
			logger.Warn("cron: invalid timezone, using fallback location",
				zap.String("timezone", cfg.Timezone), zap.String("fallback", loc.String()), zap.Error(err))
		} else {
			loc = l
		}
	}
	// SecondOptional accepts both 5-field specs and 6-field specs with seconds,
	// plus descriptors such as @every.
	parser := robfig.NewParser(robfig.SecondOptional | robfig.Minute | robfig.Hour |
		robfig.Dom | robfig.Month | robfig.Dow | robfig.Descriptor)
	s := &Scheduler{
		cfg:      cfg,
		logger:   logger,
		location: loc,
		cron: robfig.New(
			robfig.WithLocation(loc),
			robfig.WithParser(parser),
			robfig.WithLogger(robfigLogger{logger: logger}),
		),
		names:         make(map[string]struct{}),
		leases:        make(map[string]*jobLease),
		active:        make(map[string]bool),
		jobGoroutines: make(map[uint64]int),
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

// Location returns the effective scheduling location (cron.timezone when set,
// otherwise the Application/process fallback).
func (s *Scheduler) Location() *time.Location {
	if s == nil || s.location == nil {
		return time.Local
	}
	return s.location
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
// safe to call more than once. If a Stop drain is in progress, Start waits for
// that drain (including old lease release and renew-goroutine shutdown) before
// starting the next generation; calling Start from inside a job during its own
// shutdown is refused to avoid deadlocking the drain.
func (s *Scheduler) Start() {
	if !s.cfg.Enabled {
		s.logger.Info("cron: scheduler disabled (cron.enabled=false)")
		return
	}
	for {
		self := s.inJobGoroutine()
		s.lifeMu.Lock()
		if s.state == schedulerStopping {
			done := s.stopDone
			s.lifeMu.Unlock()
			if self {
				s.logger.Warn("cron: Start called from job during shutdown; ignored")
				return
			}
			if done != nil {
				<-done
			}
			continue
		}
		if s.state == schedulerRunning {
			s.lifeMu.Unlock()
			return
		}
		if s.jobCtx == nil || s.jobCtx.Err() != nil {
			s.jobCtx, s.jobCancel = context.WithCancel(context.Background())
		}
		s.generation++
		s.cron.Start()
		s.state = schedulerRunning
		s.logger.Info("cron: scheduler started")
		s.lifeMu.Unlock()
		return
	}
}

// Stop stops scheduling new runs and waits for in-flight jobs to finish. It is
// safe to call when never started and more than once. Concurrent Stop calls
// share one drain and never release leader leases before in-flight jobs end.
// A Stop called synchronously from inside a job initiates the same drain but
// returns without waiting for the calling job, so the job can finish and let
// the background drain release leases; external callers still wait.
func (s *Scheduler) Stop() {
	if s == nil {
		return
	}
	self := s.inJobGoroutine()
	s.lifeMu.Lock()
	switch s.state {
	case schedulerStopping:
		done := s.stopDone
		gen := s.generation
		deadline := s.stopDeadline
		s.lifeMu.Unlock()
		s.waitStop(done, gen, deadline, self)
		return
	case schedulerRunning:
		done, gen, deadline := s.beginStopLocked()
		wait := s.cron.Stop()
		if self {
			s.logger.Warn("cron: Stop called from job; draining asynchronously")
		}
		s.lifeMu.Unlock()
		s.finishStop(wait, done, gen, deadline, self)
		return
	default: // schedulerStopped
		if s.activeCount() == 0 && !s.hasLeases() {
			s.lifeMu.Unlock()
			return
		}
		// Jobs can be in flight even when Start was never called (manual run).
		done, gen, deadline := s.beginStopLocked()
		if self {
			s.logger.Warn("cron: Stop called from job; draining asynchronously")
		}
		s.lifeMu.Unlock()
		s.finishStop(nil, done, gen, deadline, self)
		return
	}
}

func (s *Scheduler) beginStopLocked() (chan struct{}, uint64, time.Time) {
	s.state = schedulerStopping
	s.generation++
	if s.jobCancel != nil {
		s.jobCancel()
	}
	done := make(chan struct{})
	s.stopDone = done
	s.stopDeadline = time.Now().Add(stopDrainTimeout)
	return done, s.generation, s.stopDeadline
}

// finishStop starts the background drain and, for external callers, waits up
// to the drain deadline. A blocked job never causes an early lease release.
func (s *Scheduler) finishStop(wait context.Context, done chan struct{}, gen uint64, deadline time.Time, async bool) {
	go s.completeStop(wait, done, gen)
	if !async {
		s.waitStop(done, gen, deadline, false)
	}
}

func (s *Scheduler) completeStop(wait context.Context, done chan struct{}, gen uint64) {
	if wait != nil {
		<-wait.Done()
	}
	s.waitIdle()
	s.lifeMu.Lock()
	if s.state != schedulerStopping || s.stopDone != done || s.generation != gen {
		s.lifeMu.Unlock()
		return
	}
	s.leasesMu.Lock()
	leases := s.leases
	s.leases = make(map[string]*jobLease)
	s.leasesMu.Unlock()
	s.lifeMu.Unlock()
	for name, l := range leases {
		l.shutdown(s, name)
	}
	s.lifeMu.Lock()
	s.state = schedulerStopped
	s.stopDone, s.stopDeadline = nil, time.Time{}
	close(done)
	s.lifeMu.Unlock()
}

func (s *Scheduler) waitStop(done chan struct{}, gen uint64, deadline time.Time, async bool) {
	if async || done == nil {
		return
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		s.logStopTimeout(gen)
		return
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.logStopTimeout(gen)
	}
}

func (s *Scheduler) logStopTimeout(gen uint64) {
	s.activeMu.Lock()
	names := make([]string, 0, len(s.active))
	for name := range s.active {
		names = append(names, name)
	}
	s.activeMu.Unlock()
	sort.Strings(names)
	s.logger.Warn("cron: stop timed out waiting for running jobs; lease retained until jobs finish",
		zap.Uint64("generation", gen), zap.Strings("jobs", names), zap.Duration("timeout", stopDrainTimeout))
}

func (s *Scheduler) hasLeases() bool {
	s.leasesMu.Lock()
	defer s.leasesMu.Unlock()
	return len(s.leases) > 0
}

func (s *Scheduler) activeCount() int {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	return s.activeRuns
}

func (s *Scheduler) waitIdle() {
	for {
		s.activeMu.Lock()
		if s.activeRuns == 0 {
			s.activeMu.Unlock()
			return
		}
		ch := s.activeZero
		s.activeMu.Unlock()
		if ch != nil {
			<-ch
		}
	}
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	line := buf[:n]
	const prefix = "goroutine "
	if !bytes.HasPrefix(line, []byte(prefix)) {
		return 0
	}
	var id uint64
	for _, c := range line[len(prefix):] {
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}

func (s *Scheduler) enterJobGoroutine(id uint64) {
	s.jobGoroutinesMu.Lock()
	s.jobGoroutines[id]++
	s.jobGoroutinesMu.Unlock()
}

func (s *Scheduler) leaveJobGoroutine(id uint64) {
	s.jobGoroutinesMu.Lock()
	if n := s.jobGoroutines[id]; n <= 1 {
		delete(s.jobGoroutines, id)
	} else {
		s.jobGoroutines[id] = n - 1
	}
	s.jobGoroutinesMu.Unlock()
}

func (s *Scheduler) inJobGoroutine() bool {
	id := currentGoroutineID()
	if id == 0 {
		return false
	}
	s.jobGoroutinesMu.Lock()
	defer s.jobGoroutinesMu.Unlock()
	return s.jobGoroutines[id] > 0
}

// acquireLease returns this instance's active leader lease for name, acquiring
// it when absent/lost. ok is false when another instance owns the lease. Any
// stale/lost lease entry is shut down (without deleting the key when lost) so
// its old heartbeat goroutine cannot leak into a new acquisition.
func (s *Scheduler) acquireLease(name string, base context.Context) (lease *jobLease, ok bool, err error) {
	var stale *jobLease
	s.leasesMu.Lock()
	if existing := s.leases[name]; existing != nil {
		if !existing.lost.Load() && existing.ctx.Err() == nil {
			s.leasesMu.Unlock()
			return existing, true, nil
		}
		delete(s.leases, name)
		stale = existing
	}
	s.leasesMu.Unlock()
	if stale != nil {
		stale.shutdown(s, name)
	}

	store, ok := s.lockCache.(cache.AtomicLockStore)
	if !ok || store == nil {
		return nil, false, errors.New("cron: lock cache does not support atomic locks")
	}
	l := leasepkg.New(store, cache.KeyPrefixLock+lockKeyPrefix+name, s.lockTTL, leasepkg.WithOpTimeout(s.leaseOpTimeout()))
	acquired, err := l.Acquire(base)
	if err != nil || !acquired {
		return nil, false, err
	}
	ctx, cancel := context.WithCancel(base)
	nl := &jobLease{
		lease:  l,
		ctx:    ctx,
		cancel: cancel,
	}
	nl.heartbeat = l.StartHeartbeat(ctx, leasepkg.HeartbeatHooks{
		OnLost: func(err error) {
			nl.lost.Store(true)
			// Stop cooperative work immediately; another instance may now
			// own the lease.
			cancel()
			s.logger.Warn("cron: lock lost before job finished", zap.String("job", name), zap.Error(err))
		},
		OnRenewError: func(err error) {
			s.logger.Warn("cron: renew lock", zap.String("job", name), zap.Error(err))
		},
	})

	var stale2 *jobLease
	s.leasesMu.Lock()
	if existing := s.leases[name]; existing != nil {
		if !existing.lost.Load() && existing.ctx.Err() == nil {
			s.leasesMu.Unlock()
			// Another goroutine won the race inside this process; discard ours.
			nl.heartbeat.Stop()
			cancel()
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), s.leaseOpTimeout())
			_, _ = l.Release(releaseCtx)
			releaseCancel()
			return existing, true, nil
		}
		stale2 = existing
	}
	s.leases[name] = nl
	s.leasesMu.Unlock()
	if stale2 != nil {
		stale2.shutdown(s, name)
	}
	return nl, true, nil
}

func (s *Scheduler) beginLocalRun(name string) bool {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.active[name] {
		return false
	}
	s.active[name] = true
	if s.activeRuns == 0 {
		s.activeZero = make(chan struct{})
	}
	s.activeRuns++
	return true
}

func (s *Scheduler) endLocalRun(name string) {
	s.activeMu.Lock()
	if _, ok := s.active[name]; ok {
		delete(s.active, name)
		s.activeRuns--
		if s.activeRuns == 0 && s.activeZero != nil {
			close(s.activeZero)
			s.activeZero = nil
		}
	}
	s.activeMu.Unlock()
}

// Running reports whether the scheduler is running.
func (s *Scheduler) Running() bool {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	return s.state == schedulerRunning
}

// run executes one scheduled invocation with lock handling, panic recovery and
// start/finish timing logs.
func (s *Scheduler) run(name string, job func(context.Context) error, o jobOptions) {
	s.lifeMu.Lock()
	if s.state == schedulerStopping {
		s.lifeMu.Unlock()
		s.logger.Debug("cron: job skipped, scheduler stopping", zap.String("job", name))
		return
	}
	if s.jobCtx == nil || s.jobCtx.Err() != nil {
		s.jobCtx, s.jobCancel = context.WithCancel(context.Background())
	}
	if !s.beginLocalRun(name) {
		s.lifeMu.Unlock()
		s.logger.Debug("cron: job skipped, previous run still active", zap.String("job", name))
		return
	}
	base := s.jobCtx
	s.lifeMu.Unlock()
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
	if gid := currentGoroutineID(); gid != 0 {
		s.enterJobGoroutine(gid)
		defer s.leaveJobGoroutine(gid)
	}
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
