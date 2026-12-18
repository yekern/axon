// Package database assembles gorm connections from the framework config:
// driver-specific DSN generation, connection pooling, the zap log bridge, the
// migration skeleton, and the database Provider (database.md).
package database

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// BuildDSN builds the driver-specific DSN from a connection config. The
// caller never writes a DSN by hand; only host/port/database/credentials are
// configured, with driver-specific defaults (database.md §1).
func BuildDSN(conn config.DatabaseConnection) (string, error) {
	return buildDSN(conn, time.Local)
}

func buildDSN(conn config.DatabaseConnection, loc *time.Location) (string, error) {
	if loc == nil {
		loc = time.Local
	}
	switch conn.Driver {
	case "mysql":
		if conn.Host == "" || conn.Database == "" {
			return "", fmt.Errorf("database: mysql driver requires host and database")
		}
		port := conn.Port
		if port == 0 {
			port = 3306
		}
		cfg := mysqlDriver.NewConfig()
		cfg.User = conn.Username
		cfg.Passwd = conn.Password
		cfg.Net = "tcp"
		cfg.Addr = net.JoinHostPort(conn.Host, strconv.Itoa(port))
		cfg.DBName = conn.Database
		cfg.ParseTime = true
		cfg.Loc = loc
		cfg.Params = map[string]string{"charset": "utf8mb4"}
		for k, v := range conn.Params {
			switch strings.ToLower(k) {
			case "parsetime":
				b, err := strconv.ParseBool(v)
				if err != nil {
					return "", fmt.Errorf("database: mysql param parseTime=%q: %w", v, err)
				}
				cfg.ParseTime = b
			case "loc":
				loc, err := time.LoadLocation(v)
				if err != nil {
					return "", fmt.Errorf("database: mysql param loc=%q: %w", v, err)
				}
				cfg.Loc = loc
			case "charset":
				cfg.Params["charset"] = v
			default:
				cfg.Params[k] = v
			}
		}
		return cfg.FormatDSN(), nil

	case "postgres", "postgresql":
		if conn.Host == "" || conn.Database == "" {
			return "", fmt.Errorf("database: postgres driver requires host and database")
		}
		port := conn.Port
		if port == 0 {
			port = 5432
		}
		params := map[string]string{"sslmode": "disable"}
		for k, v := range conn.Params {
			params[k] = v
		}
		parts := []string{
			"host=" + pgQuote(conn.Host),
			"port=" + strconv.Itoa(port),
			"user=" + pgQuote(conn.Username),
			"password=" + pgQuote(conn.Password),
			"dbname=" + pgQuote(conn.Database),
		}
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k+"="+pgQuote(params[k]))
		}
		return strings.Join(parts, " "), nil

	case "sqlite", "sqlite3":
		if conn.Database == "" {
			return "", fmt.Errorf("database: sqlite driver requires database (file path)")
		}
		return conn.Database, nil

	default:
		return "", fmt.Errorf("database: unsupported driver %q", conn.Driver)
	}
}

// pgQuote quotes a libpq keyword/value for a DSN. Values containing whitespace,
// single quotes, or backslashes are wrapped in single quotes with `\` and `'`
// escaped, so passwords/dbnames/params with special characters cannot corrupt
// or misparse the DSN.
func pgQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n\v\f'\\") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

// ensureSQLiteDir creates the parent directory for a sqlite file path — sqlite
// cannot create it itself and fails to open. :memory: and file: URIs are left
// untouched (the caller owns those).
func ensureSQLiteDir(dsn string) error {
	if dsn == "" || dsn == ":memory:" || strings.HasPrefix(dsn, "file:") {
		return nil
	}
	return os.MkdirAll(filepath.Dir(dsn), 0o755)
}

// NewGorm builds a gorm instance from a connection config: DSN generation,
// naming strategy (singular table names), the zap log bridge, and connection
// pooling. It does not connect (gorm opens lazily) — connectivity is validated
// during assemble via Ping.
func NewGorm(conn config.DatabaseConnection, slowSQL int) (*gorm.DB, error) {
	return NewGormWithScope(conn, slowSQL, nil)
}

// NewGormWithScope builds a gorm instance whose DSN location, timestamps and
// Model ID generation are scoped to scope (nil preserves global/default
// behavior).
func NewGormWithScope(conn config.DatabaseConnection, slowSQL int, scope *Scope) (*gorm.DB, error) {
	loc := time.Local
	if scope != nil && scope.Location != nil {
		loc = scope.Location
	}
	dsn, err := buildDSN(conn, loc)
	if err != nil {
		return nil, err
	}

	var dialector gorm.Dialector
	switch conn.Driver {
	case "mysql":
		dialector = mysql.Open(dsn)
	case "postgres", "postgresql":
		dialector = postgres.Open(dsn)
	case "sqlite", "sqlite3":
		dialector, err = newSQLiteDialector(dsn)
		if err != nil {
			return nil, err
		}
		if err = ensureSQLiteDir(dsn); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("database: unsupported driver %q", conn.Driver)
	}

	gormLogger, err := logger.NewGormAdapter(conn.LogLevel, slowSQL)
	if err != nil {
		return nil, err
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:               gormLogger,
		NamingStrategy:       schema.NamingStrategy{SingularTable: true},
		DisableAutomaticPing: true, // connectivity is validated via Manager.Validate(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("database: open %s: %w", conn.Driver, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("database: sql db: %w", err)
	}
	if conn.MaxOpenConns > 0 {
		sqlDB.SetMaxOpenConns(conn.MaxOpenConns)
	}
	if conn.MaxIdleConns > 0 {
		sqlDB.SetMaxIdleConns(conn.MaxIdleConns)
	}
	if conn.ConnMaxLifetime > 0 {
		sqlDB.SetConnMaxLifetime(time.Duration(conn.ConnMaxLifetime) * time.Second)
	}
	if scope != nil {
		ApplyScope(db, *scope)
	}
	return db, nil
}
