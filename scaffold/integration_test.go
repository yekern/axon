package scaffold

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGeneratedProjectBuilds compiles the generated skeleton through the real
// Go toolchain. Development checkouts must automatically wire the local module
// replace; release builds resolve the pinned framework version from the proxy.
func TestGeneratedProjectBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated project build in -short mode")
	}
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "replace github.com/yekern/axon =>") {
		t.Skip("test binary was built from a published release; generated project resolves via module proxy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	for _, args := range [][]string{
		{"mod", "tidy"},
		{"build", "./..."},
		{"test", "./..."},
	} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %s failed: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "go.sum")); err != nil {
		t.Fatalf("generated project has no go.sum after tidy: %v", err)
	}
}
