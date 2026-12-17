package logger

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstanceSinkOwnershipAndContextRouting(t *testing.T) {
	prev := Snapshot()
	t.Cleanup(func() {
		Sync()
		Restore(prev)
	})
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.log")
	pathB := filepath.Join(dir, "b.log")
	cfgA := testFileConfig(t)
	cfgA.File.Path = pathA
	cfgB := testFileConfig(t)
	cfgB.File.Path = pathB
	instA, err := New(cfgA)
	if err != nil {
		t.Fatal(err)
	}
	instB, err := New(cfgB)
	if err != nil {
		t.Fatal(err)
	}
	Install(instA)
	Install(instB)
	Info("global-to-b")
	ctxA := WithLogger(context.Background(), instA.Logger())
	if LoggerFromContext(ctxA) != instA.Logger() {
		t.Fatal("LoggerFromContext did not return the attached logger")
	}
	WithContext(ctxA).Info("ctx-to-a")
	Info("global-to-b-2")
	// Closing A's own sink must not close B or steal the global fallback.
	instA.Sync()
	RemoveInstance(instA)
	Info("global-to-b-after-a-removed")
	instB.Sync()
	RemoveInstance(instB)

	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	logA := read(pathA)
	logB := read(pathB)
	if !strings.Contains(logA, "ctx-to-a") {
		t.Fatalf("log A missing context line: %q", logA)
	}
	if strings.Contains(logA, "global-to-b") {
		t.Fatalf("log A received another Application's global line: %q", logA)
	}
	for _, want := range []string{"global-to-b", "global-to-b-2", "global-to-b-after-a-removed"} {
		if !strings.Contains(logB, want) {
			t.Fatalf("log B missing %q: %q", want, logB)
		}
	}
	if strings.Contains(logB, "ctx-to-a") {
		t.Fatalf("log B received context-routed line A: %q", logB)
	}
}
