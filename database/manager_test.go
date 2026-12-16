package database_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/router"
)

type mockApp struct {
	c   *container.Container
	cfg *config.Config
}

func (m *mockApp) Container() *container.Container { return m.c }
func (m *mockApp) Config() *config.Config          { return m.cfg }
func (m *mockApp) Router() *router.Router          { return nil }

func TestManager(t *testing.T) {
	dir := t.TempDir()
	m, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: filepath.Join(dir, "main.db")},
		},
	}, 0)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer m.Close()

	if m.Default() == nil || m.DB() == nil {
		t.Fatal("nil default connection")
	}
	if got := m.Names(); len(got) != 1 || got[0] != "main" {
		t.Fatalf("Names = %v", got)
	}
	if err := m.DB().Exec("SELECT 1").Error; err != nil {
		t.Fatalf("SELECT 1: %v", err)
	}
	if err := m.Validate(context.Background()); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	// default connection not configured → error
	if _, err := database.NewManager(config.DatabaseConfig{
		Default: "nope",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: ":memory:"},
		},
	}, 0); err == nil {
		t.Fatal("expected error for missing default connection")
	}
	// no connections → error
	if _, err := database.NewManager(config.DatabaseConfig{Default: "main"}, 0); err == nil {
		t.Fatal("expected error for empty connections")
	}
}

func TestMultiConn(t *testing.T) {
	dir := t.TempDir()
	m, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main":      {Driver: "sqlite", Database: filepath.Join(dir, "main.db")},
			"reporting": {Driver: "sqlite", Database: filepath.Join(dir, "reporting.db")},
		},
	}, 0)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer m.Close()

	names := m.Names()
	if len(names) != 2 || names[0] != "main" || names[1] != "reporting" {
		t.Fatalf("Names = %v", names)
	}
	if m.DB() != m.Default() {
		t.Fatal("DB() != Default()")
	}

	// distinct tables per connection, proving DB("reporting") hits its own DB
	type mainOnly struct{ ID uint }
	type reportOnly struct{ ID uint }
	if err := m.DB().AutoMigrate(&mainOnly{}); err != nil {
		t.Fatalf("migrate main: %v", err)
	}
	if err := m.DB("reporting").AutoMigrate(&reportOnly{}); err != nil {
		t.Fatalf("migrate reporting: %v", err)
	}

	if !m.DB().Migrator().HasTable("main_only") {
		t.Fatal("main missing main_only")
	}
	if m.DB().Migrator().HasTable("report_only") {
		t.Fatal("main wrongly sees report_only")
	}
	if !m.DB("reporting").Migrator().HasTable("report_only") {
		t.Fatal("reporting missing report_only")
	}
	if m.DB("reporting").Migrator().HasTable("main_only") {
		t.Fatal("reporting wrongly sees main_only")
	}

	// unknown connection panics (programming error, Boot already validated)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on unknown connection")
			}
		}()
		m.DB("nope")
	}()
}

func TestDatabaseProvider(t *testing.T) {
	app := &mockApp{
		c: container.New(),
		cfg: &config.Config{
			Database: config.DatabaseConfig{
				Default: "main",
				Connections: map[string]config.DatabaseConnection{
					"main": {Driver: "sqlite", Database: ":memory:"},
				},
			},
		},
	}

	p := database.Provider()
	if p.Name() != "database" {
		t.Fatalf("name = %q", p.Name())
	}
	if err := p.Register(app); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := p.Boot(app); err != nil {
		t.Fatalf("Boot: %v", err)
	}

	m, err := container.Resolve[*database.Manager](app.c, "database")
	if err != nil || m == nil {
		t.Fatalf("resolve database manager = %v, %v", m, err)
	}
	if err := m.Default().Exec("SELECT 1").Error; err != nil {
		t.Fatalf("SELECT 1: %v", err)
	}
}

func TestDatabaseProviderMissingConnection(t *testing.T) {
	app := &mockApp{
		c:   container.New(),
		cfg: &config.Config{Database: config.DatabaseConfig{Default: "nope"}},
	}
	if err := database.Provider().Register(app); err == nil {
		t.Fatal("expected error for missing connection")
	}
}
