package database

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
)

// Manager holds all configured database connections (default + named), built
// lazily on first access and validated at Boot (database.md §1).
type Manager struct {
	mu          sync.Mutex
	defaultName string
	slowSQL     int
	configs     map[string]config.DatabaseConnection
	conns       map[string]*gorm.DB
}

// NewManager builds a Manager from the database config. It validates that the
// default connection exists but does not connect (connections are lazy).
func NewManager(cfg config.DatabaseConfig, slowSQL int) (*Manager, error) {
	if len(cfg.Connections) == 0 {
		return nil, errors.New("database: no connections configured")
	}
	defaultName := cfg.Default
	if defaultName == "" {
		defaultName = "main"
	}
	if _, ok := cfg.Connections[defaultName]; !ok {
		return nil, fmt.Errorf("database: default connection %q not configured", defaultName)
	}
	return &Manager{
		defaultName: defaultName,
		slowSQL:     slowSQL,
		configs:     cfg.Connections,
		conns:       make(map[string]*gorm.DB),
	}, nil
}

// DB returns the named connection (no args → default), building it lazily.
// It panics only on an unknown name — a programming error, since Boot has
// already validated every configured connection — and on a build error that
// Boot's Validate should have surfaced first.
func (m *Manager) DB(name ...string) *gorm.DB {
	n := m.defaultName
	if len(name) > 0 {
		n = name[0]
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if db, ok := m.conns[n]; ok {
		return db
	}
	if _, ok := m.configs[n]; !ok {
		panic(fmt.Sprintf("database: unknown connection %q", n))
	}
	db, err := m.openLocked(n)
	if err != nil {
		panic(fmt.Sprintf("database: build connection %q: %v", n, err))
	}
	return db
}

// openLocked builds (and caches) the named connection. The caller must hold
// m.mu. It returns errors so Validate can report connection/build failures
// instead of panicking (T3: "connect failure returns error, no panic").
func (m *Manager) openLocked(n string) (*gorm.DB, error) {
	if db, ok := m.conns[n]; ok {
		return db, nil
	}
	conn := m.configs[n]
	db, err := NewGorm(conn, m.slowSQL)
	if err != nil {
		return nil, err
	}
	m.conns[n] = db
	return db, nil
}

// Default returns the default connection.
func (m *Manager) Default() *gorm.DB {
	return m.DB()
}

// Names returns all configured connection names, sorted.
func (m *Manager) Names() []string {
	names := make([]string, 0, len(m.configs))
	for name := range m.configs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Validate builds and pings every configured connection. Called at Boot so
// misconfiguration fails startup with an error rather than first use or a panic.
func (m *Manager) Validate(ctx context.Context) error {
	for _, name := range m.Names() {
		m.mu.Lock()
		db, err := m.openLocked(name)
		m.mu.Unlock()
		if err != nil {
			return fmt.Errorf("database: %q: %w", name, err)
		}
		sqlDB, err := db.DB()
		if err != nil {
			return fmt.Errorf("database: %q: %w", name, err)
		}
		if err := sqlDB.PingContext(ctx); err != nil {
			return fmt.Errorf("database: ping %q: %w", name, err)
		}
	}
	return nil
}

// Close closes all built connections. Errors are aggregated.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	for name, db := range m.conns {
		sqlDB, err := db.DB()
		if err != nil {
			errs = append(errs, fmt.Errorf("database: %q: %w", name, err))
			continue
		}
		if err := sqlDB.Close(); err != nil {
			errs = append(errs, fmt.Errorf("database: close %q: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// Provider binds the Manager as the "database" singleton and validates all
// connections at Boot (which preheats the default).
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "database" }

func (p *provider) Register(app container.Application) error {
	cfg := app.Config()
	// NewManager only validates the config (no connection); connections are
	// built lazily on first DB(name). Config errors fail here, at Register.
	m, err := NewManager(cfg.Database, cfg.Log.SlowSQL)
	if err != nil {
		return err
	}
	return app.Container().Instance("database", m)
}

func (p *provider) Boot(app container.Application) error {
	m, err := container.Resolve[*Manager](app.Container(), "database")
	if err != nil {
		return err
	}
	return m.Validate(context.Background())
}
