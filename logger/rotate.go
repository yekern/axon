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
	day       string
	now       func() time.Time
	mu        sync.Mutex
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// newRotateWriter builds a rotation-backed writer for f and returns a close
// func that stops the daily goroutine.
func newRotateWriter(f config.LogFileConfig) (io.Writer, func(), error) {
	return newRotateWriterWithClock(f, time.Now)
}

func newRotateWriterWithClock(f config.LogFileConfig, now func() time.Time) (io.Writer, func(), error) {
	if now == nil {
		now = time.Now
	}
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
		now:   now,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	if f.Daily {
		w.day = dayKey(now())
		if fi, err := os.Stat(f.Path); err == nil && !fi.IsDir() && fi.Size() > 0 {
			if fileDay := dayKey(fi.ModTime()); fileDay != w.day {
				w.day = fileDay
			}
		}
		go w.runDaily()
	}
	return w, w.close, nil
}

func dayKey(t time.Time) string {
	return t.In(time.Local).Format("2006-01-02")
}

func (w *RotateWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.rotateForNewDayLocked(); err != nil {
		return 0, err
	}
	return w.lj.Write(p)
}

// Sync flushes/closes the active file (satisfies zapcore.WriteSyncer so
// logger.Sync releases the descriptor).
func (w *RotateWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lj.Close()
}

// rotateForNewDayLocked rotates when the local calendar day changed. The
// midnight timer handles a continuously running process; the write-time check
// also covers restarts, hosts suspended across midnight, and stale log files
// left from a previous day.
func (w *RotateWriter) rotateForNewDayLocked() error {
	if !w.daily {
		return nil
	}
	now := w.now()
	today := dayKey(now)
	if w.day == "" {
		w.day = today
		return nil
	}
	if today == w.day {
		return nil
	}
	if err := w.lj.Rotate(); err != nil {
		return err
	}
	w.day = today
	return nil
}

// rotateAtMidnight is invoked by the timer; rotateForNewDayLocked keeps it
// idempotent if a Write already rotated for the new day.
func (w *RotateWriter) rotateAtMidnight() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.rotateForNewDayLocked()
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
			w.rotateAtMidnight()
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
		w.mu.Lock()
		_ = w.lj.Close()
		w.mu.Unlock()
	})
}
