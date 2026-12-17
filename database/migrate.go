package database

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/yekern/axon/database/internal/migrate"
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
type MigrationStatus = migrate.MigrationStatus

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
type Migrator = migrate.Migrator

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
