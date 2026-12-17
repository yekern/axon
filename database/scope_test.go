package database_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
)

type scopeMigrateModel struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

func TestAutoMigrateUsesDatabaseScopeEnv(t *testing.T) {
	prev := database.CurrentEnv()
	t.Cleanup(func() { database.SetEnv(prev) })

	// Global production must not block a DB explicitly scoped to local.
	database.SetEnv("production")
	localDB := newTestDB(t)
	database.ApplyScope(localDB, database.Scope{Env: "local", Location: time.UTC})
	if err := database.AutoMigrate(localDB, &scopeMigrateModel{}); err != nil {
		t.Fatalf("local-scoped AutoMigrate under global production: %v", err)
	}

	// Global local must not allow a DB explicitly scoped to production.
	database.SetEnv("local")
	prodDB := newTestDB(t)
	database.ApplyScope(prodDB, database.Scope{Env: "production", Location: time.UTC})
	if err := database.AutoMigrate(prodDB, &scopeMigrateModel{}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("production-scoped AutoMigrate error = %v, want production refusal", err)
	}
}

func TestManagerScopeControlsAutoMigrateAndUpdatesOpenConnections(t *testing.T) {
	prev := database.CurrentEnv()
	t.Cleanup(func() { database.SetEnv(prev) })
	database.SetEnv("local")

	cfg := config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: filepath.Join(t.TempDir(), "scope.db")},
		},
	}
	mgr, err := database.NewManager(cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	db := mgr.DB()
	mgr.SetScope(database.Scope{Env: "production", Location: time.UTC})
	if err := database.AutoMigrate(db, &scopeMigrateModel{}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("manager production scope AutoMigrate = %v, want refusal", err)
	}
	mgr.SetScope(database.Scope{Env: "local", Location: time.UTC})
	if err := database.AutoMigrate(db, &scopeMigrateModel{}); err != nil {
		t.Fatalf("manager local scope AutoMigrate after scope update: %v", err)
	}
	scope, ok := database.ScopeForDB(db)
	if !ok || scope.Env != "local" || scope.Location != time.UTC {
		t.Fatalf("ScopeForDB = %+v, %v", scope, ok)
	}
}
