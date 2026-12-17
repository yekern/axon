package ginadapter_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/logger/ginadapter"
)

func TestGinAdapterRedirectsDefaultWriters(t *testing.T) {
	prev := logger.Snapshot()
	t.Cleanup(func() {
		logger.Sync()
		logger.Restore(prev)
	})
	origWriter, origErrWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	t.Cleanup(func() {
		gin.DefaultWriter = origWriter
		gin.DefaultErrorWriter = origErrWriter
	})

	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := logger.Init(config.LogConfig{
		Level:  "debug",
		Format: "json",
		Output: "file",
		File: config.LogFileConfig{
			Path:       path,
			MaxSize:    100,
			MaxAge:     1,
			MaxBackups: 1,
		},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	ginadapter.Redirect()
	if _, err := gin.DefaultWriter.Write([]byte("gin debug line\n")); err != nil {
		t.Fatalf("write default writer: %v", err)
	}
	if _, err := gin.DefaultErrorWriter.Write([]byte("gin error line\n")); err != nil {
		t.Fatalf("write error writer: %v", err)
	}
	logger.Sync()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "gin debug line") || !strings.Contains(got, "gin error line") {
		t.Fatalf("gin output not redirected: %q", got)
	}

	// Deprecated logger.RedirectGin shim delegates to this registered adapter.
	logger.RedirectGin()
	if _, err := gin.DefaultWriter.Write([]byte("shim line\n")); err != nil {
		t.Fatal(err)
	}
	logger.Sync()
	b, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "shim line") {
		t.Fatalf("deprecated RedirectGin shim did not reach logger: %q", b)
	}
}
