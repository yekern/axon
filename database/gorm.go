// Package database assembles gorm connections from the framework config:
// driver-specific DSN generation, connection pooling, the zap log bridge, the
// migration skeleton, and the database Provider (database.md).
package database

import (
	"context"
	"fmt"
	"net/url"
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
	"github.com/yekern/axon/container"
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
			"host=" + conn.Host,
			"port=" + strconv.Itoa(port),
			"user=" + conn.Username,
			"password=" + conn.Password,
			"dbname=" + conn.Database,
		}
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k+"="+params[k])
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

// NewGorm builds a gorm instance from a connection config: DSN generation,
// naming strategy (singular table names), the zap log bridge, and connection
// pooling. It does not connect (gorm opens lazily) — connectivity is validated
// at Boot via Ping.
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
		dialector = sqlite.Open(dsn)
	default:
		return nil, fmt.Errorf("database: unsupported driver %q", conn.Driver)
	}

	gormLogger, err := logger.NewGormAdapter(conn.LogLevel, slowSQL)
	if err != nil {
		return nil, err
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         gormLogger,
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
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

// Provider binds the default gorm connection as the "database" singleton and
// preheats it (Ping) at Boot so misconfiguration fails startup, not later.
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "database" }

func (p *provider) Register(app container.Application) error {
	cfg := app.Config()
	name := cfg.Database.Default
	if name == "" {
		name = "main"
	}
	conn, ok := cfg.Database.Connections[name]
	if !ok {
		return fmt.Errorf("database: connection %q not configured", name)
	}
	slowSQL := cfg.Log.SlowSQL
	app.Container().Singleton("database", func() (*gorm.DB, error) {
		return NewGorm(conn, slowSQL)
	})
	return nil
}

func (p *provider) Boot(app container.Application) error {
	db, err := container.Resolve[*gorm.DB](app.Container(), "database")
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.PingContext(context.Background())
}
