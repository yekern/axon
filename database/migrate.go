package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"gorm.io/gorm"
)

// AutoMigrate is the development fast-path: gorm AutoMigrate creates tables
// from model structs. Production uses migrations only (database.md §4).
func AutoMigrate(db *gorm.DB, models ...any) error {
	if db == nil {
		return errors.New("database: nil AutoMigrate db")
	}
	env := CurrentEnv()
	if scope, ok := ScopeForDB(db); ok && scope.Env != "" {
		env = scope.Env
	}
	if env == "production" {
		return errors.New("database: AutoMigrate is disabled in production; use versioned migrations")
	}
	return db.AutoMigrate(models...)
}

// MigrationStatus is one row of Migrator.Status: a single migration source
// merged with goose_db_version state.
type MigrationStatus struct {
	Version   int64
	Name      string
	Path      string
	Applied   bool
	AppliedAt time.Time
}

// Migrator runs goose SQL migrations from Dir against a GORM connection.
// SQL files are single-file migrations with goose annotations:
//
//	-- +goose Up
//	CREATE TABLE ...;
//	-- +goose Down
//	DROP TABLE ...;
//
// Migrations are recorded by goose in goose_db_version. Go migrations
// registered with goose.AddMigration are also merged by the provider.
type Migrator struct {
	DB  *gorm.DB
	Dir string
	// Starting is called with each pending migration name before the batch is
	// applied (useful for CLI progress output).
	Starting func(name string)
}

// RunMigrations applies all pending migrations in dir. It is the legacy
// convenience wrapper around Migrator.Migrate.
func RunMigrations(db *gorm.DB, dir string) error {
	_, err := Migrator{DB: db, Dir: dir}.Migrate(context.Background())
	return err
}

// RollbackMigration rolls back the most recently applied migration using its
// goose Down block.
func RollbackMigration(db *gorm.DB, dir string) error {
	return Migrator{DB: db, Dir: dir}.Rollback(context.Background())
}

var errNoMigrations = errors.New("database: no migration files")

func (m Migrator) dir() string {
	if m.Dir == "" {
		return "./migrations"
	}
	return m.Dir
}

func gooseDialect(name string) (goose.Dialect, error) {
	switch name {
	case "sqlite", "sqlite3":
		return goose.DialectSQLite3, nil
	case "mysql":
		return goose.DialectMySQL, nil
	case "postgres", "postgresql":
		return goose.DialectPostgres, nil
	default:
		return "", fmt.Errorf("database: unsupported migration dialect %q", name)
	}
}

func (m Migrator) validateDir() error {
	dir := m.dir()
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("database: migrations dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("database: migrations path %q is not a directory", dir)
	}
	return nil
}

func (m Migrator) provider(ctx context.Context) (*goose.Provider, error) {
	if m.DB == nil {
		return nil, errors.New("database: nil migration DB")
	}
	if err := m.validateDir(); err != nil {
		return nil, err
	}
	sqlDB, err := m.DB.DB()
	if err != nil {
		return nil, fmt.Errorf("database: migration handle: %w", err)
	}
	dialect, err := gooseDialect(m.DB.Dialector.Name())
	if err != nil {
		return nil, err
	}
	opts := []goose.ProviderOption{
		goose.WithAllowOutofOrder(true),
		goose.WithLogger(goose.NopLogger()),
	}
	switch dialect {
	case goose.DialectPostgres:
		locker, err := lock.NewPostgresSessionLocker()
		if err != nil {
			return nil, fmt.Errorf("database: postgres migration locker: %w", err)
		}
		opts = append(opts, goose.WithSessionLocker(locker))
	case goose.DialectMySQL:
		// goose's table locker uses a second pool connection while the
		// provider also holds one; a one-connection pool would deadlock.
		if sqlDB.Stats().MaxOpenConnections == 1 {
			return nil, errors.New("database: mysql migration locker requires database max_open_conns >= 2")
		}
		locker, err := lock.NewMySQLTableLocker()
		if err != nil {
			return nil, fmt.Errorf("database: mysql migration locker: %w", err)
		}
		opts = append(opts, goose.WithLocker(locker))
	}
	provider, err := goose.NewProvider(dialect, sqlDB, os.DirFS(m.dir()), opts...)
	if err != nil {
		if errors.Is(err, goose.ErrNoMigrations) {
			return nil, errNoMigrations
		}
		return nil, fmt.Errorf("database: migration provider: %w", err)
	}
	return provider, nil
}

func sourceName(src *goose.Source) string {
	if src == nil {
		return ""
	}
	if src.Path != "" {
		return src.Path
	}
	return strconv.FormatInt(src.Version, 10)
}

// Migrate applies all pending migrations and returns the number applied.
func (m Migrator) Migrate(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	statuses, err := provider.Status(ctx)
	if err != nil {
		return 0, fmt.Errorf("database: migration status: %w", err)
	}
	var pending []int64
	for _, st := range statuses {
		if st.State == goose.StatePending && st.Source != nil {
			pending = append(pending, st.Source.Version)
			if m.Starting != nil {
				m.Starting(sourceName(st.Source))
			}
		}
	}
	results, err := provider.Up(ctx)
	if err != nil {
		ran := len(results)
		var partial *goose.PartialError
		if errors.As(err, &partial) && partial != nil {
			ran = len(partial.Applied)
		} else if ran == 0 && len(pending) > 0 {
			// Last-resort fallback for errors that don't wrap PartialError.
			if after, serr := provider.Status(ctx); serr == nil {
				applied := make(map[int64]bool, len(after))
				for _, st := range after {
					if st.State == goose.StateApplied && st.Source != nil {
						applied[st.Source.Version] = true
					}
				}
				for _, v := range pending {
					if applied[v] {
						ran++
					}
				}
			}
		}
		return ran, fmt.Errorf("database: migrate: %w", err)
	}
	return len(results), nil
}

// Status returns the merged filesystem/database migration state.
func (m Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return []MigrationStatus{}, nil
	}
	if err != nil {
		return nil, err
	}
	statuses, err := provider.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("database: migration status: %w", err)
	}
	out := make([]MigrationStatus, 0, len(statuses))
	for _, st := range statuses {
		if st == nil || st.Source == nil {
			continue
		}
		out = append(out, MigrationStatus{
			Version:   st.Source.Version,
			Name:      sourceName(st.Source),
			Path:      st.Source.Path,
			Applied:   st.State == goose.StateApplied,
			AppliedAt: st.AppliedAt,
		})
	}
	return out, nil
}

// Rollback rolls back the most recently applied migration (goose Down).
func (m Migrator) Rollback(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return errors.New("database: no migrations to roll back")
	}
	if err != nil {
		return err
	}
	if _, err := provider.Down(ctx); err != nil {
		if errors.Is(err, goose.ErrNoNextVersion) {
			return errors.New("database: no migrations to roll back")
		}
		return fmt.Errorf("database: rollback: %w", err)
	}
	return nil
}

// Fresh drops all tables/views and re-applies every migration from scratch.
func (m Migrator) Fresh(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.DB == nil {
		return 0, errors.New("database: nil migration DB")
	}
	if err := m.validateDir(); err != nil {
		return 0, err
	}
	// Preflight the complete migration set BEFORE dropping any tables: an
	// empty/duplicate/invalid migrations directory must never wipe a database.
	provider, err := m.provider(ctx)
	if errors.Is(err, errNoMigrations) {
		return 0, errors.New("database: fresh: no migration files; refusing to drop tables")
	}
	if err != nil {
		return 0, err
	}
	if _, err := provider.Status(ctx); err != nil {
		return 0, fmt.Errorf("database: fresh preflight: %w", err)
	}
	if err := dropAllTables(ctx, m.DB); err != nil {
		return 0, fmt.Errorf("database: fresh: %w", err)
	}
	return m.Migrate(ctx)
}

func execPinned(conn *gorm.DB, ctx context.Context, query string) error {
	rctx := context.WithoutCancel(ctx)
	if conn != nil && conn.Statement != nil {
		if pool := conn.Statement.ConnPool; pool != nil {
			if execer, ok := pool.(interface {
				ExecContext(context.Context, string, ...any) (sql.Result, error)
			}); ok {
				_, err := execer.ExecContext(rctx, query)
				return err
			}
		}
	}
	return conn.WithContext(rctx).Exec(query).Error
}

func dropAllTables(ctx context.Context, db *gorm.DB) error {
	dialect := db.Dialector.Name()
	return db.WithContext(ctx).Connection(func(conn *gorm.DB) (err error) {
		var restore func() error
		defer func() {
			if restore == nil {
				return
			}
			if rerr := restore(); rerr != nil {
				if err == nil {
					err = rerr
				} else {
					err = errors.Join(err, rerr)
				}
			}
		}()

		var views, matviews, tables []string
		switch dialect {
		case "mysql":
			var fk int
			if err := conn.Raw("SELECT @@FOREIGN_KEY_CHECKS").Scan(&fk).Error; err != nil {
				return err
			}
			if err := conn.Exec("SET FOREIGN_KEY_CHECKS = 0").Error; err != nil {
				return err
			}
			restore = func() error {
				return execPinned(conn, ctx, fmt.Sprintf("SET FOREIGN_KEY_CHECKS = %d", fk))
			}
			if err := conn.Raw("SELECT table_name FROM information_schema.views WHERE table_schema = DATABASE()").Scan(&views).Error; err != nil {
				return err
			}
			if err := conn.Raw("SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE'").Scan(&tables).Error; err != nil {
				return err
			}
		case "postgres":
			if err := conn.Raw("SELECT table_name FROM information_schema.views WHERE table_schema = current_schema()").Scan(&views).Error; err != nil {
				return err
			}
			if err := conn.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'm' AND n.nspname = current_schema()`).Scan(&matviews).Error; err != nil {
				return err
			}
			if err := conn.Raw("SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'").Scan(&tables).Error; err != nil {
				return err
			}
		default: // sqlite
			var fk int
			if err := conn.Raw("PRAGMA foreign_keys").Scan(&fk).Error; err != nil {
				return err
			}
			if err := conn.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
				return err
			}
			restore = func() error {
				return execPinned(conn, ctx, fmt.Sprintf("PRAGMA foreign_keys = %d", fk))
			}
			if err := conn.Raw("SELECT name FROM sqlite_master WHERE type = 'view' AND name NOT LIKE 'sqlite_%'").Scan(&views).Error; err != nil {
				return err
			}
			if err := conn.Raw("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&tables).Error; err != nil {
				return err
			}
		}
		for _, v := range views {
			stmt := "DROP VIEW IF EXISTS " + quoteIdent(dialect, v)
			if dialect == "postgres" {
				stmt += " CASCADE"
			}
			if err := conn.Exec(stmt).Error; err != nil {
				return err
			}
		}
		for _, mv := range matviews {
			if err := conn.Exec("DROP MATERIALIZED VIEW IF EXISTS " + quoteIdent(dialect, mv) + " CASCADE").Error; err != nil {
				return err
			}
		}
		for _, t := range tables {
			stmt := "DROP TABLE IF EXISTS " + quoteIdent(dialect, t)
			if dialect == "postgres" {
				stmt += " CASCADE"
			}
			if err := conn.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func quoteIdent(dialect, name string) string {
	if dialect == "mysql" {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
