// Package logger is the unified logging entry point. Business code, gorm, and
// gin all log through the single global zap logger built by Init (logger.md).
package logger

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/yekern/axon/config"
)

// loggerState is an immutable snapshot of the package-level logger fields.
// Readers load it atomically; writers replace it under stateMu.
type loggerState struct {
	global *zap.Logger
	// skip reports the caller of the package wrapper functions (Debug/Info/…)
	// rather than the wrapper itself.
	skip   *zap.Logger
	stopFn func() // stops the daily rotation goroutine / file sink
	life   *loggerLife
}

// loggerLife tracks the ownership of one initialized logger's background/file
// sink. Replacing a logger retires its life; if a Snapshot still references it
// (for failed-startup rollback) the actual close is deferred until the last
// snapshot releases it. A stopped/closed sink can never be revived.
type loggerLife struct {
	mu      sync.Mutex
	stopFn  func()
	stopped bool
	refs    int
	retired bool
}

func newLoggerLife(stopFn func()) *loggerLife {
	if stopFn == nil {
		return nil
	}
	return &loggerLife{stopFn: stopFn}
}

func (l *loggerLife) retain() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.refs++
	l.mu.Unlock()
}

func (l *loggerLife) release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.refs > 0 {
		l.refs--
	}
	var fn func()
	if l.refs == 0 && l.retired {
		fn = l.takeStopLocked()
	}
	l.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (l *loggerLife) retire() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.retired = true
	var fn func()
	if l.refs == 0 {
		fn = l.takeStopLocked()
	}
	l.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (l *loggerLife) revive() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if !l.stopped {
		l.retired = false
	}
	l.mu.Unlock()
}

func (l *loggerLife) stopNow() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.retired = false
	fn := l.takeStopLocked()
	l.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (l *loggerLife) takeStopLocked() func() {
	if l.stopped {
		return nil
	}
	l.stopped = true
	fn := l.stopFn
	l.stopFn = nil
	return fn
}

func (l *loggerLife) isStopped() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopped
}

var (
	stateMu      sync.Mutex
	current      atomic.Pointer[loggerState]
	defaultState = &loggerState{skip: zap.NewNop()}
)

func loadState() *loggerState {
	if s := current.Load(); s != nil {
		return s
	}
	return defaultState
}

// Init builds the global logger from cfg. It must be called (once) before any
// logging; bootstrap invokes it as its step 3.
func Init(cfg config.LogConfig) error {
	st, err := buildState(cfg)
	if err != nil {
		return err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	// Retire the previous logger. When a Snapshot still references its sink,
	// the close is deferred until that snapshot is restored/released so a
	// failed boot can roll back to a live (not closed) sink.
	if old := current.Load(); old != nil {
		retireStateLocked(old)
	}
	current.Store(st)
	return nil
}

func buildState(cfg config.LogConfig) (*loggerState, error) {
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return nil, err
	}
	var enc zapcore.Encoder
	switch cfg.Format {
	case "json":
		enc = zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	case "console":
		enc = zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	default:
		return nil, fmt.Errorf("logger: unsupported format %q", cfg.Format)
	}
	w, closeFn, err := buildWriter(cfg)
	if err != nil {
		return nil, err
	}
	lg := zap.New(zapcore.NewCore(enc, zapcore.AddSync(w), level), zap.AddCaller())
	sk := lg.WithOptions(zap.AddCallerSkip(1))
	life := newLoggerLife(closeFn)
	var stopFn func()
	if life != nil {
		stopFn = life.stopNow
	}
	return &loggerState{global: lg, skip: sk, stopFn: stopFn, life: life}, nil
}

func retireStateLocked(s *loggerState) {
	if s == nil {
		return
	}
	if s.life != nil {
		s.life.retire()
	} else if s.stopFn != nil {
		s.stopFn()
	}
}

// buildWriter resolves the output sink for cfg.Output.
func buildWriter(cfg config.LogConfig) (io.Writer, func(), error) {
	switch cfg.Output {
	case "stdout":
		return os.Stdout, nil, nil
	case "stderr":
		return os.Stderr, nil, nil
	case "file":
		return newRotateWriter(cfg.File)
	case "both":
		fw, closeFn, err := newRotateWriter(cfg.File)
		if err != nil {
			return nil, nil, err
		}
		return io.MultiWriter(os.Stdout, fw), closeFn, nil
	default:
		return nil, nil, fmt.Errorf("logger: unsupported output %q", cfg.Output)
	}
}

// State is an opaque snapshot of the package-level logger. Bootstrap uses
// Snapshot/Restore to roll back a failed startup without leaking the previous
// process-global logger configuration.
type State struct {
	global *zap.Logger
	skip   *zap.Logger
	stopFn func()
	life   *loggerLife
}

// Snapshot captures the current global logger state and retains ownership of
// its sink until Restore or Release is called.
func Snapshot() State {
	stateMu.Lock()
	defer stateMu.Unlock()
	s := loadState()
	if s.life != nil {
		s.life.retain()
	}
	return State{global: s.global, skip: s.skip, stopFn: s.stopFn, life: s.life}
}

// Release drops a Snapshot's reference to the captured logger without
// restoring it. Use this after a successful startup so a retired previous
// logger can finish closing.
func Release(s State) {
	if s.life != nil {
		s.life.release()
	}
}

// Restore stops the current logger's background writer, if any, and restores
// the captured state. A captured sink that was already stopped/closed is never
// resurrected; Restore leaves the current logger untouched in that case.
// Callers that want to flush the current logger should call Sync before Restore.
func Restore(s State) {
	stateMu.Lock()
	var stopFn func()
	old := current.Load()
	if s.life != nil {
		if s.life.isStopped() {
			s.life.release()
			stateMu.Unlock()
			return
		}
		s.life.revive()
		if old == nil || old.life != s.life {
			if old != nil {
				if old.life != nil {
					old.life.retire()
				} else {
					stopFn = old.stopFn
				}
			}
			sk := s.skip
			if sk == nil {
				sk = defaultState.skip
			}
			current.Store(&loggerState{global: s.global, skip: sk, stopFn: s.stopFn, life: s.life})
		}
		// Drop the snapshot reference; the restored active logger is not
		// retired, so release only affects a retired deferred lifecycle.
		s.life.release()
		stateMu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return
	}
	// Legacy state without a lifecycle (e.g. tests injecting loggerState):
	// avoid stopping the current sink when restoring the same logger identity.
	if old != nil && old.life != nil {
		old.life.retire()
	} else if old != nil && old.stopFn != nil && old.global != s.global {
		stopFn = old.stopFn
	}
	sk := s.skip
	if sk == nil {
		sk = defaultState.skip
	}
	current.Store(&loggerState{global: s.global, skip: sk, stopFn: s.stopFn})
	stateMu.Unlock()
	if stopFn != nil {
		stopFn()
	}
}

// L returns the global logger. Before Init it returns a no-op logger.
func L() *zap.Logger {
	if s := loadState(); s.global != nil {
		return s.global
	}
	return zap.NewNop()
}

// Debug logs at debug level.
func Debug(msg string, fields ...zap.Field) { loadState().skip.Debug(msg, fields...) }

// Info logs at info level.
func Info(msg string, fields ...zap.Field) { loadState().skip.Info(msg, fields...) }

// Warn logs at warn level.
func Warn(msg string, fields ...zap.Field) { loadState().skip.Warn(msg, fields...) }

// Error logs at error level.
func Error(msg string, fields ...zap.Field) { loadState().skip.Error(msg, fields...) }

// With returns a logger derived with the given structured fields.
func With(fields ...zap.Field) *zap.Logger { return L().With(fields...) }

// Named returns a logger with the given module name.
func Named(name string) *zap.Logger { return L().Named(name) }

// Sync stops the rotation goroutine and flushes buffered logs. Call it on
// shutdown (bootstrap defer).
func Sync() {
	stateMu.Lock()
	s := loadState()
	var stopFn func()
	if s.life != nil {
		s.life.stopNow()
		current.Store(&loggerState{global: s.global, skip: s.skip, life: s.life})
	} else {
		stopFn = s.stopFn
		if s.stopFn != nil {
			current.Store(&loggerState{global: s.global, skip: s.skip})
		}
	}
	lg := s.global
	stateMu.Unlock()
	if stopFn != nil {
		stopFn()
	}
	if lg != nil {
		_ = lg.Sync()
	}
}
