package axon_test

import (
	"testing"

	"github.com/yekern/axon"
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
	// Ability fields are nil until bootstrap assembles them.
	if app.DB() != nil || app.Cache() != nil || app.Redis() != nil ||
		app.JWT() != nil || app.Authorizer() != nil || app.Filesystem() != nil ||
		app.Router() != nil || app.Logger() != nil || app.Config() != nil {
		t.Fatal("ability fields should be nil before assembly")
	}
}

func TestProvider(t *testing.T) {
	app := axon.NewApplication("demo", "1.0.0")
	called := false
	p := axon.Provider(func(a *axon.Application) error { called = true; return nil })
	if err := p(app); err != nil {
		t.Fatalf("Provider: %v", err)
	}
	if !called {
		t.Fatal("provider func not called")
	}
}
