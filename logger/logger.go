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
	stopFn func() // stops the daily rotation goroutine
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
	level, err := parseLevel(cfg.Level)
	if err != nil {
		return err
	}

	var enc zapcore.Encoder
	switch cfg.Format {
	case "json":
		enc = zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	case "console":
		enc = zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	default:
		return fmt.Errorf("logger: unsupported format %q", cfg.Format)
	}

	w, closeFn, err := buildWriter(cfg)
	if err != nil {
		return err
	}
	lg := zap.New(zapcore.NewCore(enc, zapcore.AddSync(w), level), zap.AddCaller())
	sk := lg.WithOptions(zap.AddCallerSkip(1))

	stateMu.Lock()
	defer stateMu.Unlock()
	// Stop any previous logger's rotation goroutine before replacing it (Init
	// may run more than once in tests/embedded apps).
	if old := current.Load(); old != nil && old.stopFn != nil {
		old.stopFn()
	}
	current.Store(&loggerState{global: lg, skip: sk, stopFn: closeFn})
	return nil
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
}

// Snapshot captures the current global logger state.
func Snapshot() State {
	stateMu.Lock()
	defer stateMu.Unlock()
	s := loadState()
	return State{global: s.global, skip: s.skip, stopFn: s.stopFn}
}

// Restore stops the current logger's background writer, if any, and restores
// the captured state. Callers that want to flush the current logger should
// call Sync before Restore.
func Restore(s State) {
	stateMu.Lock()
	defer stateMu.Unlock()
	if old := current.Load(); old != nil && old.stopFn != nil {
		old.stopFn()
	}
	sk := s.skip
	if sk == nil {
		sk = defaultState.skip
	}
	current.Store(&loggerState{global: s.global, skip: sk, stopFn: s.stopFn})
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
	defer stateMu.Unlock()
	s := loadState()
	if s.stopFn != nil {
		s.stopFn()
		current.Store(&loggerState{global: s.global, skip: s.skip})
	}
	if s.global != nil {
		_ = s.global.Sync()
	}
}
