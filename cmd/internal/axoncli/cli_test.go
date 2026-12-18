package axoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIVersion(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })

	Version = "v9.9.9"
	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}} {
		root, err := NewRootCommand()
		if err != nil {
			t.Fatalf("NewRootCommand: %v", err)
		}
		var out strings.Builder
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if got := strings.TrimSpace(out.String()); got != "axon version v9.9.9" {
			t.Fatalf("%v output = %q, want %q", args, got, "axon version v9.9.9")
		}
	}

	Version = ""
	if got := resolveVersion(); got == "" {
		t.Fatal("resolveVersion returned empty for local test build")
	}
}

func TestMakeCommandSubdirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/demo\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"app", "internal"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	root, err := NewRootCommand()
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	root.SetArgs([]string{"make", "handler", "admin/User"})
	if err := root.Execute(); err != nil {
		t.Fatalf("make handler admin/User: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/handlers/admin/user.go"))
	if err != nil {
		t.Fatalf("missing generated handler: %v", err)
	}
	if !strings.Contains(string(b), "package admin") {
		t.Fatalf("generated handler missing package admin:\n%s", b)
	}
}
