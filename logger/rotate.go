package logger

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/yekern/axon/config"
)

// RotateWriter wraps lumberjack (size/age/backup rotation) with an optional
// midnight rotation goroutine (daily). Both strategies stack: size triggers a
// roll-over when the file exceeds MaxSize MB; daily archives the active file at
// each local midnight.
type RotateWriter struct {
	lj        *lumberjack.Logger
	daily     bool
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// newRotateWriter builds a rotation-backed writer for f and returns a close
// func that stops the daily goroutine.
func newRotateWriter(f config.LogFileConfig) (io.Writer, func(), error) {
	if f.Path == "" {
		return nil, nil, fmt.Errorf("logger: empty log file path")
	}
	if dir := filepath.Dir(f.Path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, fmt.Errorf("logger: create log dir: %w", err)
		}
	}

	lj := &lumberjack.Logger{
		Filename:   f.Path,
		MaxSize:    f.MaxSize,
		MaxAge:     f.MaxAge,
		MaxBackups: f.MaxBackups,
		LocalTime:  f.LocalTime,
		Compress:   f.Compress,
	}

	w := &RotateWriter{
		lj:    lj,
		daily: f.Daily,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	if f.Daily {
		go w.runDaily()
	}
	return w, w.close, nil
}

func (w *RotateWriter) Write(p []byte) (int, error) {
	return w.lj.Write(p)
}

// Sync flushes/closes the active file (satisfies zapcore.WriteSyncer so
// logger.Sync releases the descriptor).
func (w *RotateWriter) Sync() error {
	return w.lj.Close()
}

// runDaily rotates the active file at each local midnight.
func (w *RotateWriter) runDaily() {
	defer close(w.done)
	for {
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		t := time.NewTimer(time.Until(next))
		select {
		case <-t.C:
			w.lj.Rotate()
		case <-w.stop:
			t.Stop()
			return
		}
	}
}

func (w *RotateWriter) close() {
	w.closeOnce.Do(func() {
		if w.daily {
			close(w.stop)
			<-w.done
		}
		_ = w.lj.Close()
	})
}
