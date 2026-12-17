// Package database assembles gorm connections from the framework config:
// driver-specific DSN generation, connection pooling, the zap log bridge, the
// migration skeleton, and the database Provider (database.md).
package database

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// BuildDSN builds the driver-specific DSN from a connection config. The
// caller never writes a DSN by hand; only host/port/database/credentials are
// configured, with driver-specific defaults (database.md §1).
func BuildDSN(conn config.DatabaseConnection) (string, error) {
	switch conn.Driver {
	case "mysql":
		if conn.Host == "" || conn.Database == "" {
			return "", fmt.Errorf("database: mysql driver requires host and database")
		}
		port := conn.Port
		if port == 0 {
			port = 3306
		}
		vals := url.Values{}
		vals.Set("charset", "utf8mb4")
		vals.Set("parseTime", "True")
		vals.Set("loc", "Local")
		for k, v := range conn.Params {
			vals.Set(k, v)
		}
		return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?%s",
			conn.Username, conn.Password, conn.Host, port, conn.Database, vals.Encode()), nil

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
	dsn, err := BuildDSN(conn)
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
		if err := ensureSQLiteDir(dsn); err != nil {
			return nil, err
		}
		dialector = sqlite.Open(dsn)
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
	return db, nil
}
