package logger

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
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

func TestGinAdapter(t *testing.T) {
	cfg := testFileConfig(t)
	if err := Init(cfg); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer Sync()

	RedirectGin()
	if _, err := gin.DefaultWriter.Write([]byte("gin debug line\n")); err != nil {
		t.Fatalf("write default writer: %v", err)
	}
	if _, err := gin.DefaultErrorWriter.Write([]byte("gin error line\n")); err != nil {
		t.Fatalf("write error writer: %v", err)
	}
	Sync()
	got := readLog(t, cfg.File.Path)
	if !strings.Contains(got, "gin debug line") || !strings.Contains(got, "gin error line") {
		t.Fatalf("gin output not redirected: %q", got)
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
