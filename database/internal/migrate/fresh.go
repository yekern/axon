package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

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
