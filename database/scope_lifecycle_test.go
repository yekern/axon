package database_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
)

func TestManagerCloseUnregistersDBScopeRegistry(t *testing.T) {
	prevEnv := database.CurrentEnv()
	prevStrategy := database.IDStrategy()
	prevNode := database.SnowflakeNodeID()
	t.Cleanup(func() {
		database.SetEnv(prevEnv)
		database.SetIDStrategy(prevStrategy)
		_ = database.SetNodeID(prevNode)
	})
	database.SetEnv("production")
	cfg := config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: filepath.Join(t.TempDir(), "scope-lifecycle.db")},
		},
	}
	mgr, err := database.NewManager(cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	before := database.ScopeRegistrySize()
	db := mgr.DB()
	mgr.SetScope(database.Scope{Env: "local", Location: time.UTC, IDStrategy: "uuid", SnowflakeNode: 7})
	if size := database.ScopeRegistrySize(); size != before+1 {
		t.Fatalf("scope registry size = %d, want %d", size, before+1)
	}
	if scope, ok := database.ScopeForDB(db); !ok || scope.Env != "local" || scope.IDStrategy != "uuid" || scope.SnowflakeNode != 7 {
		t.Fatalf("ScopeForDB before close = %+v, %v", scope, ok)
	}
	if err := database.AutoMigrate(db, &scopeMigrateModel{}); err != nil {
		t.Fatalf("local-scoped AutoMigrate before close: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := database.ScopeForDB(db); ok {
		t.Fatal("ScopeForDB still present after Manager.Close")
	}
	if size := database.ScopeRegistrySize(); size != before {
		t.Fatalf("scope registry size after close = %d, want %d", size, before)
	}
	// Registry removal makes AutoMigrate fall back to the process-global env;
	// global production must now reject without touching the closed DB.
	if err := database.AutoMigrate(db, &scopeMigrateModel{}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("AutoMigrate after scope unregister = %v, want production refusal", err)
	}
}

func TestApplyScopeReplaceAndUnregisterIdempotent(t *testing.T) {
	db := newTestDB(t)
	before := database.ScopeRegistrySize()
	database.ApplyScope(db, database.Scope{Env: "local", Location: time.UTC})
	database.ApplyScope(db, database.Scope{Env: "dev", IDStrategy: "uuid", SnowflakeNode: 5})
	if size := database.ScopeRegistrySize(); size != before+1 {
		t.Fatalf("duplicate ApplyScope registry size = %d, want %d", size, before+1)
	}
	if scope, ok := database.ScopeForDB(db); !ok || scope.Env != "dev" || scope.IDStrategy != "uuid" || scope.SnowflakeNode != 5 {
		t.Fatalf("ScopeForDB after replace = %+v, %v", scope, ok)
	}
	database.UnregisterScope(db)
	database.UnregisterScope(db)
	database.UnregisterScope(nil)
	if _, ok := database.ScopeForDB(db); ok {
		t.Fatal("ScopeForDB still present after UnregisterScope")
	}
	if size := database.ScopeRegistrySize(); size != before {
		t.Fatalf("scope registry size after unregister = %d, want %d", size, before)
	}
}
