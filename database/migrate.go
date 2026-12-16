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

// EnsureMigrationTable creates the version bookkeeping table.
func EnsureMigrationTable(db *gorm.DB) error {
	return db.Migrator().CreateTable(&Migration{})
}

// RunMigrations applies pending versioned SQL migrations from dir (files named
// <version>_<name>.up.sql), recording each applied version in schema_migrations.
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
		if err := db.Exec(string(sql)).Error; err != nil {
			return fmt.Errorf("database: migrate %s: %w", f.version, err)
		}
		if err := db.Create(&Migration{Version: f.version, AppliedAt: time.Now()}).Error; err != nil {
			return err
		}
	}
	return nil
}

// RollbackMigration rolls back the latest applied migration (applies its
// .down.sql and removes the version).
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
	if err := db.Exec(string(sql)).Error; err != nil {
		return fmt.Errorf("database: rollback %s: %w", latest.Version, err)
	}
	return db.Delete(&Migration{}, "version = ?", latest.Version).Error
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
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), suffix) {
			continue
		}
		base := strings.TrimSuffix(e.Name(), suffix)
		version := base
		if i := strings.IndexByte(base, '_'); i >= 0 {
			version = base[:i]
		}
		files = append(files, migrationFile{version: version, path: filepath.Join(dir, e.Name())})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].version < files[j].version })
	return files, nil
}
