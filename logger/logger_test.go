package logger

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
)

func testFileConfig(t *testing.T) config.LogConfig {
	t.Helper()
	dir := t.TempDir()
	return config.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "file",
		File: config.LogFileConfig{
			Path:       filepath.Join(dir, "app.log"),
			MaxSize:    100,
			MaxAge:     7,
			MaxBackups: 5,
			Daily:      false,
			LocalTime:  true,
			Compress:   false,
		},
	}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	return string(b)
}

func TestInit(t *testing.T) {
	cfg := testFileConfig(t)
	if err := Init(cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	Info("hello", zap.String("k", "v"))
	Sync()
	got := readLog(t, cfg.File.Path)
	if !strings.Contains(got, "hello") || !strings.Contains(got, "v") {
		t.Fatalf("log missing content: %q", got)
	}
}

func TestInitRejectsBadConfig(t *testing.T) {
	if err := Init(config.LogConfig{Level: "nope", Format: "json", Output: "stdout"}); err == nil {
		t.Fatal("expected error for bad level")
	}
	if err := Init(config.LogConfig{Level: "info", Format: "yaml", Output: "stdout"}); err == nil {
		t.Fatal("expected error for bad format")
	}
	if err := Init(config.LogConfig{Level: "info", Format: "json", Output: "nowhere"}); err == nil {
		t.Fatal("expected error for bad output")
	}
}

func TestRotate(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	w, closeFn, err := newRotateWriter(config.LogFileConfig{
		Path: p, MaxSize: 1, MaxBackups: 3, Compress: false,
	})
	if err != nil {
		t.Fatalf("newRotateWriter: %v", err)
	}
	defer closeFn()

	chunk := strings.Repeat("a", 512*1024) // 512KB
	for range 3 {                          // 1.5MB total exceeds MaxSize=1MB
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected >=2 files after size rotation, got %d", len(entries))
	}

	// daily rotation goroutine starts and stops cleanly
	w2, close2, err := newRotateWriter(config.LogFileConfig{
		Path: filepath.Join(dir, "daily.log"), Daily: true,
	})
	if err != nil {
		t.Fatalf("newRotateWriter daily: %v", err)
	}
	if _, err := w2.Write([]byte("x")); err != nil {
		t.Fatalf("write daily: %v", err)
	}
	close2() // must not hang
}

func TestDailyRotationOnDateChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	now := time.Now()
	clock := func() time.Time { return now }
	w, closeFn, err := newRotateWriterWithClock(config.LogFileConfig{
		Path: path, MaxSize: 100, MaxBackups: 10, Daily: true, LocalTime: true, Compress: false,
	}, clock)
	if err != nil {
		t.Fatalf("newRotateWriterWithClock: %v", err)
	}
	defer closeFn()
	rw := w.(*RotateWriter)

	if _, err := w.Write([]byte("day-1-first\n")); err != nil {
		t.Fatalf("write day1: %v", err)
	}
	if _, err := w.Write([]byte("day-1-second\n")); err != nil {
		t.Fatalf("write day1 second: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("same-day daily writer entries = %v, err=%v, want only active file", entries, err)
	}

	now = now.AddDate(0, 0, 1)
	if _, err := w.Write([]byte("day-2\n")); err != nil {
		t.Fatalf("write day2: %v", err)
	}
	// The midnight callback must be idempotent after Write already rotated.
	rw.rotateAtMidnight()
	closeFn()
	closeFn() // idempotent close must not panic or hang

	got := readLog(t, path)
	if !strings.Contains(got, "day-2") || strings.Contains(got, "day-1") {
		t.Fatalf("active log after daily rotation = %q, want day-2 only", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries after one daily rotation = %v, want active + one backup", entries)
	}
	var backup string
	for _, e := range entries {
		if e.Name() == "app.log" {
			continue
		}
		backup = filepath.Join(dir, e.Name())
	}
	if backup == "" || !strings.Contains(readLog(t, backup), "day-1") {
		t.Fatalf("backup %q does not contain day-1 logs", backup)
	}
}

func TestDailyRotationAfterRestartNextDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	now := time.Now()
	clock := func() time.Time { return now }
	cfg := config.LogFileConfig{
		Path: path, MaxSize: 100, MaxBackups: 10, Daily: true, LocalTime: true, Compress: false,
	}
	w1, close1, err := newRotateWriterWithClock(cfg, clock)
	if err != nil {
		t.Fatalf("writer day1: %v", err)
	}
	if _, err := w1.Write([]byte("before-restart\n")); err != nil {
		t.Fatalf("write day1: %v", err)
	}
	close1()

	now = now.AddDate(0, 0, 1)
	w2, close2, err := newRotateWriterWithClock(cfg, clock)
	if err != nil {
		t.Fatalf("writer day2: %v", err)
	}
	defer close2()
	if _, err := w2.Write([]byte("after-restart\n")); err != nil {
		t.Fatalf("write day2: %v", err)
	}
	close2()

	got := readLog(t, path)
	if !strings.Contains(got, "after-restart") || strings.Contains(got, "before-restart") {
		t.Fatalf("active log after next-day restart = %q, want only new day", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("entries after next-day restart = %v, want archived previous file", entries)
	}
	found := false
	for _, e := range entries {
		if e.Name() == "app.log" {
			continue
		}
		if strings.Contains(readLog(t, filepath.Join(dir, e.Name())), "before-restart") {
			found = true
		}
	}
	if !found {
		t.Fatalf("previous day's log was not archived after restart: %v", entries)
	}
}

func TestGormAdapter(t *testing.T) {
	cfg := testFileConfig(t)
	if err := Init(cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Sync()

	a, err := NewGormAdapter("warn", 200)
	if err != nil {
		t.Fatalf("NewGormAdapter: %v", err)
	}

	// slow query (1s > 200ms) → warn
	a.Trace(context.Background(), time.Now().Add(-time.Second), func() (string, int64) {
		return "SELECT * FROM users WHERE password = ?", 1
	}, nil)
	// error → error
	a.Trace(context.Background(), time.Now(), func() (string, int64) {
		return "INSERT INTO users (name) VALUES ('bob')", 0
	}, errors.New("boom"))

	Sync()
	got := readLog(t, cfg.File.Path)
	if !strings.Contains(got, "slow sql") {
		t.Fatalf("missing slow sql warn: %q", got)
	}
	if !strings.Contains(got, "gorm error") {
		t.Fatalf("missing gorm error: %q", got)
	}
	if !strings.Contains(got, "***") {
		t.Fatalf("SQL masking not applied: %q", got)
	}
}

func TestLoggerCoreDependencyGraphExcludesGin(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list deps: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "github.com/gin-gonic/gin") {
		t.Fatalf("logger core dependency graph must not include gin:\n%s", out)
	}
}

func TestMask(t *testing.T) {
	out := Mask("token=abc123&password=s3cret&phone=13800138000")
	for _, secret := range []string{"abc123", "s3cret", "13800138000"} {
		if strings.Contains(out, secret) {
			t.Fatalf("Mask leaked %q in %q", secret, out)
		}
	}
	if !strings.Contains(out, "***") {
		t.Fatalf("expected masked marker in %q", out)
	}

	quoted := Mask("WHERE `users`.`password` = 's3cret' AND \"accounts\".\"token\" = 'tok123'")
	for _, secret := range []string{"s3cret", "tok123"} {
		if strings.Contains(quoted, secret) {
			t.Fatalf("Mask leaked quoted SQL value %q in %q", secret, quoted)
		}
	}
	if !strings.Contains(quoted, "***") {
		t.Fatalf("quoted SQL values not masked: %q", quoted)
	}
}

func TestRequestID(t *testing.T) {
	ctx := WithRequestID(context.Background(), "req-123")
	if got := FromRequestID(ctx); got != "req-123" {
		t.Fatalf("FromRequestID = %q", got)
	}
	if got := FromRequestID(context.Background()); got != "" {
		t.Fatalf("FromRequestID on empty ctx = %q", got)
	}

	cfg := testFileConfig(t)
	if err := Init(cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Sync()
	WithContext(ctx).Info("with-request-id")
	Sync()
	if got := readLog(t, cfg.File.Path); !strings.Contains(got, "req-123") {
		t.Fatalf("WithContext missing request_id: %q", got)
	}
}

func isolateLoggerState(t *testing.T) {
	t.Helper()
	orig := Snapshot()
	t.Cleanup(func() {
		Sync()
		Restore(orig)
	})
}

func TestConcurrentInitLoggingAndSync(t *testing.T) {
	isolateLoggerState(t)
	cfg := config.LogConfig{Level: "error", Format: "console", Output: "stdout"}
	const (
		logWorkers = 4
		logIters   = 500
		initIters  = 80
		syncIters  = 50
	)
	start := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 1)
	for range logWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := range logIters {
				Debug("debug", zap.String("k", "v"))
				Info("info", zap.String("k", "v"))
				Warn("warn", zap.String("k", "v"))
				if j%20 == 0 {
					Error("error", zap.String("k", "v"))
				}
				_ = With(zap.String("k", "v"))
				_ = Named("worker")
				_ = L()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for range initIters {
			if err := Init(cfg); err != nil {
				select {
				case errCh <- err:
				default:
				}
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for range syncIters {
			_ = Snapshot()
			Sync()
		}
	}()
	close(start)
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatalf("Init: %v", err)
	default:
	}
}

func TestSnapshotRestoreDefersSinkClose(t *testing.T) {
	isolateLoggerState(t)
	oldCfg := testFileConfig(t)
	oldCfg.Output = "file"
	oldCfg.File.Daily = true
	oldCfg.File.Path = filepath.Join(t.TempDir(), "old.log")
	if err := Init(oldCfg); err != nil {
		t.Fatalf("Init old: %v", err)
	}
	oldLogger := L()
	snap := Snapshot()
	if snap.life == nil {
		t.Fatal("file logger Snapshot has no lifecycle")
	}
	oldLife := snap.life

	newCfg := testFileConfig(t)
	newCfg.Output = "file"
	newCfg.File.Path = filepath.Join(t.TempDir(), "new.log")
	if err := Init(newCfg); err != nil {
		t.Fatalf("Init new: %v", err)
	}
	newLife := loadState().life
	if newLife == nil {
		t.Fatal("new file logger has no lifecycle")
	}
	if oldLife.isStopped() {
		t.Fatal("Init closed previous sink while Snapshot held it for rollback")
	}

	Restore(snap)
	if oldLife.isStopped() {
		t.Fatal("Restore restored a stopped/closed sink")
	}
	if !newLife.isStopped() {
		t.Fatal("Restore did not stop the replaced logger sink")
	}
	if L() != oldLogger {
		t.Fatal("Restore did not restore the previous logger identity")
	}
	Info("after-restore")
	Sync()
	if got := readLog(t, oldCfg.File.Path); !strings.Contains(got, "after-restore") {
		t.Fatalf("restored logger did not write to its original sink: %q", got)
	}
}

func TestRestoreRefusesClosedSnapshotAndReleaseClosesRetired(t *testing.T) {
	isolateLoggerState(t)
	cfgA := testFileConfig(t)
	cfgA.Output = "file"
	cfgA.File.Daily = true
	cfgA.File.Path = filepath.Join(t.TempDir(), "a.log")
	if err := Init(cfgA); err != nil {
		t.Fatalf("Init A: %v", err)
	}
	snap := Snapshot()
	if snap.life == nil {
		t.Fatal("file logger Snapshot has no lifecycle")
	}
	Sync() // closes the sink captured by snap
	if !snap.life.isStopped() {
		t.Fatal("Sync did not stop the logger sink")
	}
	cfgB := testLogConfig("error")
	if err := Init(cfgB); err != nil {
		t.Fatalf("Init B: %v", err)
	}
	bLogger := L()
	Restore(snap)
	if L() != bLogger {
		t.Fatal("Restore resurrected an already-closed sink")
	}
	if !snap.life.isStopped() {
		t.Fatal("closed snapshot lifecycle unexpectedly revived")
	}

	// Release of a retired-but-retained sink closes it once ownership drops.
	cfgC := testFileConfig(t)
	cfgC.Output = "file"
	cfgC.File.Daily = true
	cfgC.File.Path = filepath.Join(t.TempDir(), "c.log")
	if err := Init(cfgC); err != nil {
		t.Fatalf("Init C: %v", err)
	}
	snapC := Snapshot()
	cfgD := testLogConfig("error")
	if err := Init(cfgD); err != nil {
		t.Fatalf("Init D: %v", err)
	}
	if snapC.life.isStopped() {
		t.Fatal("retained retired sink closed before Release")
	}
	Release(snapC)
	if !snapC.life.isStopped() {
		t.Fatal("Release did not stop retired sink")
	}
}

func testLogConfig(level string) config.LogConfig {
	return config.LogConfig{Level: level, Format: "console", Output: "stdout"}
}

func TestInitAndSyncManageRotationLifecycle(t *testing.T) {
	isolateLoggerState(t)

	// Init must stop the previous logger's rotation hook before replacing it.
	var oldStopped atomic.Bool
	stateMu.Lock()
	current.Store(&loggerState{
		global: zap.NewNop(),
		skip:   zap.NewNop(),
		stopFn: func() { oldStopped.Store(true) },
	})
	stateMu.Unlock()
	if err := Init(config.LogConfig{Level: "error", Format: "console", Output: "stdout"}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !oldStopped.Load() {
		t.Fatal("Init did not stop previous rotation hook")
	}
	if s := loadState(); s.stopFn != nil {
		t.Fatal("stdout logger unexpectedly has a rotation stop hook")
	}

	// Sync must invoke and clear the stop hook while preserving the active logger.
	var synced atomic.Bool
	stateMu.Lock()
	s := loadState()
	current.Store(&loggerState{
		global: s.global,
		skip:   s.skip,
		stopFn: func() { synced.Store(true) },
	})
	stateMu.Unlock()
	Sync()
	if !synced.Load() {
		t.Fatal("Sync did not stop rotation hook")
	}
	if s2 := loadState(); s2.stopFn != nil || s2.global != s.global {
		t.Fatal("Sync did not clear stop hook or preserve active logger")
	}

	// Re-initializing with daily file rotation replaces the hook; Sync stops it.
	dir := t.TempDir()
	cfg1 := testFileConfig(t)
	cfg1.Output = "file"
	cfg1.File.Path = filepath.Join(dir, "one.log")
	cfg1.File.Daily = true
	if err := Init(cfg1); err != nil {
		t.Fatalf("Init cfg1: %v", err)
	}
	s1 := loadState()
	if s1.stopFn == nil {
		t.Fatal("daily file logger missing rotation stop hook")
	}
	cfg2 := testFileConfig(t)
	cfg2.Output = "file"
	cfg2.File.Path = filepath.Join(dir, "two.log")
	cfg2.File.Daily = true
	if err := Init(cfg2); err != nil {
		t.Fatalf("Init cfg2: %v", err)
	}
	s2 := loadState()
	if s2.stopFn == nil || s2.global == s1.global {
		t.Fatal("re-Init did not replace rotation state")
	}
	Info("after-reinit")
	Sync()
	if s3 := loadState(); s3.stopFn != nil || s3.global != s2.global {
		t.Fatal("Sync did not clear rotation hook for daily log")
	}
	if got := readLog(t, cfg2.File.Path); !strings.Contains(got, "after-reinit") {
		t.Fatalf("re-initialized logger lost log output: %q", got)
	}

	// Rotation can be restarted after Sync.
	cfg3 := testFileConfig(t)
	cfg3.Output = "file"
	cfg3.File.Path = filepath.Join(dir, "three.log")
	cfg3.File.Daily = true
	if err := Init(cfg3); err != nil {
		t.Fatalf("Init cfg3: %v", err)
	}
	if s4 := loadState(); s4.stopFn == nil {
		t.Fatal("logger did not restart rotation hook after Sync")
	}
	Sync()
}
