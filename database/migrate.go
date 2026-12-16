package database

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

// AutoMigrate is the development fast-path: gorm AutoMigrate creates tables
// from model structs. Production uses versioned migrations only (bootstrap
// rejects AutoMigrate when app.env=production; see database.md §4).
func AutoMigrate(db *gorm.DB, models ...any) error {
	return db.AutoMigrate(models...)
}

// Migration is one row of the schema_migrations bookkeeping table.
type Migration struct {
	Version   string    `gorm:"primaryKey;size:191"`
	AppliedAt time.Time
}

// TableName pins the bookkeeping table to schema_migrations (SingularTable
// would otherwise derive "migration").
func (Migration) TableName() string { return "schema_migrations" }

// EnsureMigrationTable creates the version bookkeeping table if absent.
func EnsureMigrationTable(db *gorm.DB) error {
	if db.Migrator().HasTable(&Migration{}) {
		return nil
	}
	return db.Migrator().CreateTable(&Migration{})
}

// RunMigrations applies pending versioned SQL migrations from dir (files named
// <version>_<name>.up.sql), recording each applied version in schema_migrations.
// Each SQL statement and its bookkeeping row commit in one transaction.
func RunMigrations(db *gorm.DB, dir string) error {
	if err := EnsureMigrationTable(db); err != nil {
		return err
	}
	files, err := migrationFiles(dir, ".up.sql")
	if err != nil {
		return err
	}
	for _, f := range files {
		applied, err := migrationApplied(db, f.version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		sql, err := os.ReadFile(f.path)
		if err != nil {
			return err
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			for _, stmt := range splitSQLStatements(string(sql)) {
				if err := tx.Exec(stmt).Error; err != nil {
					return fmt.Errorf("database: migrate %s: %w", f.version, err)
				}
			}
			return tx.Create(&Migration{Version: f.version, AppliedAt: time.Now()}).Error
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// RollbackMigration rolls back the latest applied migration (applies its
// .down.sql and removes the version), in one transaction.
func RollbackMigration(db *gorm.DB, dir string) error {
	if err := EnsureMigrationTable(db); err != nil {
		return err
	}
	var latest Migration
	if err := db.Order("version desc").First(&latest).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errors.New("database: no migrations to roll back")
		}
		return err
	}
	files, err := migrationFiles(dir, ".down.sql")
	if err != nil {
		return err
	}
	var downPath string
	for _, f := range files {
		if f.version == latest.Version {
			downPath = f.path
			break
		}
	}
	if downPath == "" {
		return fmt.Errorf("database: no .down.sql for version %q", latest.Version)
	}
	sql, err := os.ReadFile(downPath)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, stmt := range splitSQLStatements(string(sql)) {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("database: rollback %s: %w", latest.Version, err)
			}
		}
		return tx.Delete(&Migration{}, "version = ?", latest.Version).Error
	})
}

// splitSQLStatements splits a migration file into statements on ';' outside
// single/double quotes and line/block comments. MySQL's default DSN does not
// enable multiStatements, so a multi-statement .sql must be executed one
// statement at a time within the migration transaction.
func splitSQLStatements(sql string) []string {
	var stmts []string
	var b strings.Builder
	var inSingle, inDouble, inLineComment, inBlockComment bool
	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case inLineComment:
			b.WriteRune(r)
			if r == '\n' {
				inLineComment = false
			}
		case inBlockComment:
			if r == '*' && i+1 < len(runes) && runes[i+1] == '/' {
				b.WriteString("*/")
				i++
				inBlockComment = false
			} else {
				b.WriteRune(r)
			}
		case inSingle:
			b.WriteRune(r)
			if r == '\\' && i+1 < len(runes) {
				b.WriteRune(runes[i+1])
				i++
			} else if r == '\'' {
				inSingle = false
			}
		case inDouble:
			b.WriteRune(r)
			if r == '\\' && i+1 < len(runes) {
				b.WriteRune(runes[i+1])
				i++
			} else if r == '"' {
				inDouble = false
			}
		default:
			switch {
			case r == '\'':
				inSingle = true
				b.WriteRune(r)
			case r == '"':
				inDouble = true
				b.WriteRune(r)
			case r == '-' && i+1 < len(runes) && runes[i+1] == '-':
				inLineComment = true
				b.WriteString("--")
				i++
			case r == '/' && i+1 < len(runes) && runes[i+1] == '*':
				inBlockComment = true
				b.WriteString("/*")
				i++
			case r == ';':
				if s := strings.TrimSpace(b.String()); s != "" {
					stmts = append(stmts, s)
				}
				b.Reset()
			default:
				b.WriteRune(r)
			}
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

func migrationApplied(db *gorm.DB, version string) (bool, error) {
	var count int64
	if err := db.Model(&Migration{}).Where("version = ?", version).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

type migrationFile struct {
	version string
	path    string
}

func migrationFiles(dir, suffix string) ([]migrationFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []migrationFile
	seen := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), suffix) {
			continue
		}
		base := strings.TrimSuffix(e.Name(), suffix)
		version := base
		if i := strings.IndexByte(base, '_'); i >= 0 {
			version = base[:i]
		}
		if prev, dup := seen[version]; dup {
			return nil, fmt.Errorf("database: duplicate migration version %q (%s and %s)", version, prev, e.Name())
		}
		seen[version] = e.Name()
		files = append(files, migrationFile{version: version, path: filepath.Join(dir, e.Name())})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].version < files[j].version })
	return files, nil
}
