package migrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"gorm.io/gorm"
)

// Migrator runs goose SQL migrations from Dir against a GORM connection.
type Migrator struct {
	DB  *gorm.DB
	Dir string
	// Starting is called with each pending migration name before the batch is
	// applied (useful for CLI progress output).
	Starting func(name string)
}

var errNoMigrations = errors.New("database: no migration files")

func (m Migrator) dir() string {
	if m.Dir == "" {
		return "./database/migrations"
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
