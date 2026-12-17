package bootflow

import (
	"path/filepath"
	"testing"

	"github.com/yekern/axon/bootstrap/internal/runtime"
	bootoptions "github.com/yekern/axon/bootstrap/options"
)

func TestBootstrapConfigFailureDoesNotActivateApplication(t *testing.T) {
	_, err := Bootstrap(bootoptions.Options{
		Name:       "bootflow-test",
		Version:    "0.0.0",
		ConfigPath: filepath.Join(t.TempDir(), "missing.toml"),
	}, ProfileFull)
	if err == nil {
		t.Fatal("expected missing config to fail bootstrap")
	}
	if app := runtime.CurrentActiveApplication(); app != nil {
		t.Fatalf("failed bootstrap activated an application: %v", app.Name())
	}
}
