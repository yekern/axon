package testutil

import (
	"fmt"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
)

var dbSeq atomic.Uint64

type dbOptions struct {
	conn          config.DatabaseConnection
	models        []any
	migrationsDir string
	migrationsSet bool
	customConn    bool
}

// DBOption configures TestDB.
type DBOption func(*dbOptions)

// WithModels runs database.AutoMigrate for the given models after the DB is
// created.
func WithModels(models ...any) DBOption {
	return func(o *dbOptions) { o.models = append(o.models, models...) }
}

// WithMigrations runs versioned SQL migrations from dir (see
// database.RunMigrations).
func WithMigrations(dir string) DBOption {
	return func(o *dbOptions) {
		o.migrationsDir = dir
		o.migrationsSet = true
	}
}

// WithConnection overrides the default per-test sqlite in-memory connection
// (e.g. to test mysql/postgres semantics against an explicit test database).
func WithConnection(conn config.DatabaseConnection) DBOption {
	return func(o *dbOptions) {
		o.conn = conn
		o.customConn = true
	}
}

// TestDB opens an isolated sqlite in-memory database (unique shared-cache DSN
// per test), optionally runs migrations/AutoMigrate, and closes the underlying
// connection on test cleanup.
func TestDB(t *testing.T, opts ...DBOption) *gorm.DB {
	t.Helper()
	o := &dbOptions{
		conn: config.DatabaseConnection{
			Driver:   "sqlite",
			Database: fmt.Sprintf("file:testutil-%d?mode=memory&cache=shared", dbSeq.Add(1)),
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	db, err := database.NewGorm(o.conn, 0)
	if err != nil {
		t.Fatalf("testutil: TestDB: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("testutil: TestDB handle: %v", err)
	}
	// The default shared-cache in-memory sqlite DB must stay on one pooled
	// connection: concurrent writers on multiple connections hit SQLITE_LOCKED
	// (busy_timeout does not cover shared-cache table locks), and closing the
	// last connection must end the memory database.
	if !o.customConn {
		sqlDB.SetMaxOpenConns(1)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if o.migrationsSet {
		if err := database.RunMigrations(db, o.migrationsDir); err != nil {
			t.Fatalf("testutil: TestDB migrations: %v", err)
		}
	}
	if len(o.models) > 0 {
		if err := database.AutoMigrate(db, o.models...); err != nil {
			t.Fatalf("testutil: TestDB auto-migrate: %v", err)
		}
	}
	return db
}
