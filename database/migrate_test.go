package database_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/yekern/axon/database"
)

var migrateTestDBSeq atomic.Uint64

func openMigrateTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:migrate-test-%d?mode=memory&cache=shared", migrateTestDBSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

func writeGooseMigration(t *testing.T, dir, file, up, down string) {
	t.Helper()
	body := "-- +goose Up\n" + up + "\n"
	if down != "" {
		body += "-- +goose Down\n" + down + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
		t.Fatalf("write migration %s: %v", file, err)
	}
}

func TestMigrateGooseAndStatus(t *testing.T) {
	dir := t.TempDir()
	writeGooseMigration(t, dir, "00001_create_users.sql",
		"CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT);",
		"DROP TABLE users;")
	writeGooseMigration(t, dir, "00003_create_tags.sql",
		"CREATE TABLE tags (id INTEGER PRIMARY KEY);",
		"DROP TABLE tags;")

	db := openMigrateTestDB(t)
	ctx := context.Background()
	var started []string
	m := database.Migrator{DB: db, Dir: dir, Starting: func(name string) { started = append(started, name) }}
	ran, err := m.Migrate(ctx)
	if err != nil || ran != 2 {
		t.Fatalf("first Migrate = %d, %v; want 2", ran, err)
	}
	if len(started) != 2 || !strings.Contains(started[0], "create_users") || !strings.Contains(started[1], "create_tags") {
		t.Fatalf("started order = %v", started)
	}
	if !db.Migrator().HasTable("users") || !db.Migrator().HasTable("tags") {
		t.Fatal("applied migration tables missing")
	}
	if !db.Migrator().HasTable("goose_db_version") {
		t.Fatal("goose_db_version table missing")
	}
	if ran, err := m.Migrate(ctx); err != nil || ran != 0 {
		t.Fatalf("second Migrate = %d, %v; want 0", ran, err)
	}

	// Out-of-order pending migration is applied because the provider allows it.
	writeGooseMigration(t, dir, "00002_create_posts.sql",
		"CREATE TABLE posts (id INTEGER PRIMARY KEY);",
		"DROP TABLE posts;")
	if ran, err := m.Migrate(ctx); err != nil || ran != 1 {
		t.Fatalf("out-of-order Migrate = %d, %v; want 1", ran, err)
	}
	if !db.Migrator().HasTable("posts") {
		t.Fatal("out-of-order migration table missing")
	}

	writeGooseMigration(t, dir, "00004_create_orders.sql",
		"CREATE TABLE orders (id INTEGER PRIMARY KEY);",
		"DROP TABLE orders;")
	statuses, err := m.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if len(statuses) != 4 {
		t.Fatalf("statuses len = %d, want 4", len(statuses))
	}
	byVersion := map[int64]database.MigrationStatus{}
	for _, st := range statuses {
		byVersion[st.Version] = st
	}
	for _, v := range []int64{1, 2, 3} {
		if !byVersion[v].Applied || byVersion[v].AppliedAt.IsZero() {
			t.Fatalf("version %d status = %+v, want applied with time", v, byVersion[v])
		}
	}
	if byVersion[4].Applied {
		t.Fatalf("version 4 should be pending: %+v", byVersion[4])
	}
	if !strings.Contains(byVersion[1].Name, "create_users") {
		t.Fatalf("version 1 name = %q", byVersion[1].Name)
	}

	// Duplicate versions are rejected.
	dupDir := t.TempDir()
	writeGooseMigration(t, dupDir, "00001_a.sql", "SELECT 1;", "")
	writeGooseMigration(t, dupDir, "00001_b.sql", "SELECT 2;", "")
	if _, err := (database.Migrator{DB: db, Dir: dupDir}).Migrate(ctx); err == nil {
		t.Fatal("duplicate version should error")
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	writeGooseMigration(t, dir, "00001_create_users.sql",
		"CREATE TABLE users (id INTEGER PRIMARY KEY);", "DROP TABLE users;")
	writeGooseMigration(t, dir, "00002_bad.sql",
		"CREATE TABLE flights (id INTEGER PRIMARY KEY);\nINSERT INTO missing_table VALUES (1);",
		"DROP TABLE flights;")
	writeGooseMigration(t, dir, "00003_create_tags.sql",
		"CREATE TABLE tags (id INTEGER PRIMARY KEY);", "DROP TABLE tags;")
	db := openMigrateTestDB(t)
	m := database.Migrator{DB: db, Dir: dir}
	ran, err := m.Migrate(context.Background())
	if err == nil {
		t.Fatal("expected migration failure")
	}
	if ran != 1 {
		t.Fatalf("ran = %d, want 1 before failure", ran)
	}
	if !db.Migrator().HasTable("users") {
		t.Fatal("first migration should be applied")
	}
	if db.Migrator().HasTable("flights") || db.Migrator().HasTable("tags") {
		t.Fatal("failed and later migrations must not be applied")
	}
	statuses, err := m.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	for _, st := range statuses {
		if st.Version == 1 && !st.Applied {
			t.Fatalf("version 1 should be applied: %+v", st)
		}
		if st.Version > 1 && st.Applied {
			t.Fatalf("version %d should be pending: %+v", st.Version, st)
		}
	}
}

func TestMigrateRollback(t *testing.T) {
	dir := t.TempDir()
	writeGooseMigration(t, dir, "00001_create_users.sql",
		"CREATE TABLE users (id INTEGER PRIMARY KEY);", "DROP TABLE users;")
	db := openMigrateTestDB(t)
	m := database.Migrator{DB: db, Dir: dir}
	if ran, err := m.Migrate(context.Background()); err != nil || ran != 1 {
		t.Fatalf("Migrate = %d, %v", ran, err)
	}
	if err := m.Rollback(context.Background()); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if db.Migrator().HasTable("users") {
		t.Fatal("users should be dropped by goose Down")
	}
	if err := m.Rollback(context.Background()); err == nil || !strings.Contains(err.Error(), "no migrations") {
		t.Fatalf("second Rollback = %v", err)
	}
}

func TestMigrateFresh(t *testing.T) {
	dir := t.TempDir()
	writeGooseMigration(t, dir, "00001_create_users.sql",
		"CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT);", "DROP TABLE users;")
	db := openMigrateTestDB(t)
	m := database.Migrator{DB: db, Dir: dir}
	if ran, err := m.Migrate(context.Background()); err != nil || ran != 1 {
		t.Fatalf("Migrate = %d, %v", ran, err)
	}
	if err := db.Exec("INSERT INTO users (name) VALUES ('old')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE extra_table (id INTEGER)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE VIEW users_view AS SELECT * FROM users").Error; err != nil {
		t.Fatal(err)
	}
	ran, err := m.Fresh(context.Background())
	if err != nil || ran != 1 {
		t.Fatalf("Fresh = %d, %v; want 1", ran, err)
	}
	if !db.Migrator().HasTable("users") {
		t.Fatal("users missing after fresh")
	}
	if db.Migrator().HasTable("extra_table") {
		t.Fatal("extra_table should be dropped by fresh")
	}
	var views int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='view' AND name='users_view'").Scan(&views).Error; err != nil || views != 0 {
		t.Fatalf("view count after fresh = %d, %v", views, err)
	}
	var count int64
	if err := db.Table("users").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("users count after fresh = %d, %v", count, err)
	}
	if !db.Migrator().HasTable("goose_db_version") {
		t.Fatal("goose_db_version missing after fresh")
	}
}

func TestMigrateFreshPreflightBeforeDrop(t *testing.T) {
	db := openMigrateTestDB(t)
	if err := db.Exec("CREATE TABLE keep_me (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Empty migrations directory must fail before dropping any table.
	empty := database.Migrator{DB: db, Dir: t.TempDir()}
	if _, err := empty.Fresh(ctx); err == nil || !strings.Contains(err.Error(), "no migration files") {
		t.Fatalf("empty Fresh = %v, want no migration files", err)
	}
	if !db.Migrator().HasTable("keep_me") {
		t.Fatal("empty Fresh dropped existing tables")
	}

	// Duplicate migration versions must fail provider preflight before drop.
	dupDir := t.TempDir()
	for _, name := range []string{"00001_a.sql", "00001_b.sql"} {
		if err := os.WriteFile(filepath.Join(dupDir, name), []byte(
			"-- +goose Up\nCREATE TABLE dup_users (id INTEGER PRIMARY KEY);\n-- +goose Down\nDROP TABLE dup_users;\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dup := database.Migrator{DB: db, Dir: dupDir}
	if _, err := dup.Fresh(ctx); err == nil {
		t.Fatal("duplicate-version Fresh should fail")
	}
	if !db.Migrator().HasTable("keep_me") {
		t.Fatal("duplicate-version Fresh dropped existing tables before preflight")
	}
}

func TestMigrateNoTransaction(t *testing.T) {
	dir := t.TempDir()
	// VACUUM cannot run inside a transaction, so this migration fails if goose
	// ignores the NO TRANSACTION annotation.
	if err := os.WriteFile(filepath.Join(dir, "00001_no_tx.sql"), []byte(
		"-- +goose NO TRANSACTION\n-- +goose Up\nCREATE TABLE things (id INTEGER PRIMARY KEY);\nVACUUM;\n-- +goose Down\nDROP TABLE things;\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	db := openMigrateTestDB(t)
	ran, err := (database.Migrator{DB: db, Dir: dir}).Migrate(context.Background())
	if err != nil || ran != 1 {
		t.Fatalf("Migrate = %d, %v", ran, err)
	}
	if !db.Migrator().HasTable("things") {
		t.Fatal("NO TRANSACTION migration did not run")
	}
}

func TestMigrateMissingDirDoesNotDropTables(t *testing.T) {
	db := openMigrateTestDB(t)
	if err := db.Exec("CREATE TABLE keep_me (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatal(err)
	}
	m := database.Migrator{DB: db, Dir: filepath.Join(t.TempDir(), "missing")}
	ctx := context.Background()
	if _, err := m.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "migrations dir") {
		t.Fatalf("migrate missing dir err = %v", err)
	}
	if _, err := m.Status(ctx); err == nil || !strings.Contains(err.Error(), "migrations dir") {
		t.Fatalf("status missing dir err = %v", err)
	}
	if _, err := m.Fresh(ctx); err == nil || !strings.Contains(err.Error(), "migrations dir") {
		t.Fatalf("fresh missing dir err = %v", err)
	}
	if !db.Migrator().HasTable("keep_me") {
		t.Fatal("fresh must not drop tables when migrations dir is missing")
	}
}

func TestMigrateFreshPreservesForeignKeysSetting(t *testing.T) {
	dir := t.TempDir()
	writeGooseMigration(t, dir, "00001_create_users.sql",
		"CREATE TABLE users (id INTEGER PRIMARY KEY);", "DROP TABLE users;")
	db := openMigrateTestDB(t)
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatal(err)
	}
	var before int
	if err := db.Raw("PRAGMA foreign_keys").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	if before != 1 {
		t.Fatalf("foreign_keys before fresh = %d, want 1", before)
	}
	if _, err := (database.Migrator{DB: db, Dir: dir}).Fresh(context.Background()); err != nil {
		t.Fatalf("Fresh: %v", err)
	}
	var after int
	if err := db.Raw("PRAGMA foreign_keys").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("foreign_keys after fresh = %d, want %d", after, before)
	}
}

func TestMigrateEmptyAndNil(t *testing.T) {
	dir := t.TempDir()
	db := openMigrateTestDB(t)
	m := database.Migrator{DB: db, Dir: dir}
	if statuses, err := m.Status(context.Background()); err != nil || len(statuses) != 0 {
		t.Fatalf("empty Status = %v, %v", statuses, err)
	}
	if ran, err := m.Migrate(context.Background()); err != nil || ran != 0 {
		t.Fatalf("empty Migrate = %d, %v", ran, err)
	}
	if err := m.Rollback(context.Background()); err == nil {
		t.Fatal("empty Rollback should error")
	}
	if _, err := (database.Migrator{}).Migrate(context.Background()); err == nil {
		t.Fatal("nil DB Migrate should error")
	}
	if _, err := (database.Migrator{}).Status(context.Background()); err == nil {
		t.Fatal("nil DB Status should error")
	}
}
