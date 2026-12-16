package axon_test

import (
	"testing"

	"github.com/yekern/axon"
	"github.com/yekern/axon/container"
)

func TestNewApplication(t *testing.T) {
	app := axon.NewApplication("demo", "1.0.0")
	if app.Name() != "demo" {
		t.Fatalf("Name = %q, want demo", app.Name())
	}
	if app.Version() != "1.0.0" {
		t.Fatalf("Version = %q, want 1.0.0", app.Version())
	}
	if app.Env() != "local" {
		t.Fatalf("Env = %q, want local", app.Env())
	}
	if app.Container() == nil {
		t.Fatal("Container() = nil")
	}
}

func TestApplicationResolve(t *testing.T) {
	app := axon.NewApplication("demo", "1.0.0")
	if err := app.Container().Instance("cfg", "ok"); err != nil {
		t.Fatalf("Instance: %v", err)
	}
	got, err := app.Resolve[string]("cfg")
	if err != nil || got != "ok" {
		t.Fatalf("Resolve = %q, %v; want ok", got, err)
	}
}

func TestApplicationSatisfiesContainer(t *testing.T) {
	var app container.Application = axon.NewApplication("demo", "1.0.0")
	if app.Container() == nil {
		t.Fatal("Container() = nil")
	}
}
