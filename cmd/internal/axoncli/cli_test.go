package axoncli

import (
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
