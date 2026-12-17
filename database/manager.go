package database

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
)

// Manager holds all configured database connections (default + named), built
// lazily on first access and validated via Validate (database.md §1).
type Manager struct {
	mu          sync.Mutex
	defaultName string
	slowSQL     int
	configs     map[string]config.DatabaseConnection
	conns       map[string]*gorm.DB
	scope       *Scope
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

// SetScope binds Application-scoped env/ID strategy/snowflake node/location to
// this manager. Connections already opened are updated immediately; future
// connections inherit the scope when built.
func (m *Manager) SetScope(scope Scope) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.scope = &scope
	for _, db := range m.conns {
		ApplyScope(db, scope)
	}
	m.mu.Unlock()
}

// Scope returns the bound Application scope, or false when the manager uses
// process-global compatibility defaults.
func (m *Manager) Scope() (Scope, bool) {
	if m == nil {
		return Scope{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.scope == nil {
		return Scope{}, false
	}
	return *m.scope, true
}

// DB returns the named connection (no args → default), building it lazily.
// It panics only on an unknown name — a programming error, since Validate has
// already validated every configured connection — and on a build error that
// Validate should have surfaced first.
func (m *Manager) DB(name ...string) *gorm.DB {
	n := m.defaultName
	if len(name) > 0 && name[0] != "" {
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
	db, err := NewGormWithScope(conn, m.slowSQL, m.scope)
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

// From returns the connection for a call: the transaction bound to ctx (when
// it belongs to the selected connection) or the selected connection. name
// selects a named connection (default when omitted). Use it for raw gorm
// queries that Repository does not wrap, so they too propagate into a
// transaction.
func (m *Manager) From(ctx context.Context, name ...string) *gorm.DB {
	return resolveDB(ctx, m.DB(name...))
}

// Transaction runs fn in a transaction on the default connection. fn's ctx
// carries the transaction, so Repository/DB operations inside fn resolve to it
// automatically (transaction propagation, Laravel-for-Go model). An existing
// transaction on ctx is reused as a savepoint, not a second transaction.
func (m *Manager) Transaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return m.From(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(withTx(ctx, tx))
	})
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

// Validate builds and pings every configured connection. Called during assemble so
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
		UnregisterScope(db)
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
