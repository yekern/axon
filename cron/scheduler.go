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

	lifeMu  sync.Mutex // serializes Start/Stop and guards running
	running bool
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
		names: make(map[string]struct{}),
	}
	if cfg.LockTTL > 0 {
		s.lockTTL = time.Duration(cfg.LockTTL) * time.Second
		if _, ok := store.(cache.AtomicLockStore); ok {
			s.lockCache = store
		}
	}
	return s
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
	s.cron.Start()
	s.running = true
	s.logger.Info("cron: scheduler started")
}

// Stop stops scheduling new runs and waits for in-flight jobs to finish. It is
// safe to call when never started and more than once.
func (s *Scheduler) Stop() {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if !s.running {
		return
	}
	<-s.cron.Stop().Done()
	s.running = false
	s.logger.Info("cron: scheduler stopped")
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
	ctx := context.Background()
	if o.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.timeout)
		defer cancel()
	}

	if s.lockTTL > 0 {
		l := lock.New(s.lockCache, lockKeyPrefix+name, s.lockTTL)
		ok, err := l.Acquire(ctx)
		if err != nil {
			s.logger.Error("cron: acquire lock", zap.String("job", name), zap.Error(err))
			return
		}
		if !ok {
			s.logger.Debug("cron: job skipped, lock held by another instance", zap.String("job", name))
			return
		}
		stopRenew := s.startRenew(l, name)
		defer func() {
			stopRenew()
			if _, err := l.Release(context.Background()); err != nil {
				s.logger.Warn("cron: release lock", zap.String("job", name), zap.Error(err))
			}
		}()
	}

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

// startRenew refreshes the lock periodically while the job runs so a job that
// outlives lock_ttl keeps ownership. The returned function stops the renewer.
func (s *Scheduler) startRenew(l *lock.Lock, name string) func() {
	interval := s.lockTTL / 3
	if interval < time.Millisecond {
		interval = time.Millisecond
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				ok, err := l.Renew(context.Background())
				if err != nil {
					s.logger.Warn("cron: renew lock", zap.String("job", name), zap.Error(err))
					continue
				}
				if !ok {
					s.logger.Warn("cron: lock lost before job finished", zap.String("job", name))
					return
				}
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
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
