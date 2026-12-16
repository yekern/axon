package database

import (
	"time"

	"gorm.io/gorm"
)

// AutoMigrate is the development fast-path: gorm AutoMigrate creates tables
// from model structs. Production uses versioned migrations only (bootstrap
// rejects AutoMigrate when app.env=production; see database.md §4).
func AutoMigrate(db *gorm.DB, models ...any) error {
	return db.AutoMigrate(models...)
}

// Migration is one row of the schema_migrations bookkeeping table used by the
// versioned migration engine (T8's migrate command).
type Migration struct {
	Version   string    `gorm:"primaryKey;size:191"`
	AppliedAt time.Time
}

// EnsureMigrationTable creates the version bookkeeping table.
func EnsureMigrationTable(db *gorm.DB) error {
	return db.Migrator().CreateTable(&Migration{})
}
