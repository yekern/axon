package scaffold

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateRefusesNonEmptyTarget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(marker, []byte("user data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(dir, "example.com/demo", ""); err == nil {
		t.Fatal("Generate into non-empty dir should fail")
	}
	b, err := os.ReadFile(marker)
	if err != nil || string(b) != "user data" {
		t.Fatalf("existing file was modified: %q, %v", b, err)
	}
}

func TestMakeRefusesOverwriteAndLeadingUnderscore(t *testing.T) {
	dir := projectDir(t)
	if err := Make(dir, "handler", "Backup", ""); err != nil {
		t.Fatalf("Make handler: %v", err)
	}
	dst := filepath.Join(dir, "internal/handlers/backup.go")
	orig, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := Make(dir, "handler", "Backup", ""); err == nil {
		t.Fatal("re-running make on an existing file should fail")
	}
	after, err := os.ReadFile(dst)
	if err != nil || string(after) != string(orig) {
		t.Fatal("existing generated file was overwritten")
	}
	for _, name := range []string{"_user", "_", "_order_paid"} {
		if err := Make(dir, "handler", name, ""); err == nil {
			t.Fatalf("Make accepted invalid name %q", name)
		}
	}
}
