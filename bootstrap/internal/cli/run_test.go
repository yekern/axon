package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/seed"
)

type testSeedFunc func(context.Context) error

func (f testSeedFunc) Run(ctx context.Context) error { return f(ctx) }

func TestSeedCmd(t *testing.T) {
	const name = "users"
	var runs atomic.Int32
	seed.Register(name, testSeedFunc(func(context.Context) error {
		runs.Add(1)
		return nil
	}))
	localBoot := func() (*axon.Application, error) {
		return axon.NewApplication("test", "0.0.0"), nil
	}
	prodBoot := func() (*axon.Application, error) {
		app := axon.NewApplication("test", "0.0.0")
		app.SetEnv("production")
		return app, nil
	}
	run := func(boot func() (*axon.Application, error), args ...string) error {
		root := &cobra.Command{Use: "axon", SilenceUsage: true, SilenceErrors: true}
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		root.AddCommand(newSeedCmd(boot))
		root.SetArgs(args)
		return root.Execute()
	}

	// Local --only runs the selected seeder through cobra flag parsing.
	if err := run(localBoot, "seed", "--only", name); err != nil {
		t.Fatalf("seed --only: %v", err)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}

	// Production requires --force.
	if err := run(prodBoot, "seed", "--only", name); err == nil ||
		!strings.Contains(err.Error(), "production") || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("production seed error = %v", err)
	}
	if runs.Load() != 1 {
		t.Fatalf("production guard still ran seeder: %d", runs.Load())
	}
	if err := run(prodBoot, "seed", "--only", name, "--force"); err != nil {
		t.Fatalf("production seed --force: %v", err)
	}
	if runs.Load() != 2 {
		t.Fatalf("runs after --force = %d, want 2", runs.Load())
	}

	// Explicit blank --only must not fall back to a full run.
	if err := run(localBoot, "seed", "--only", ""); err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Fatalf("blank --only error = %v", err)
	}
	if runs.Load() != 2 {
		t.Fatalf("blank --only ran seeder: %d", runs.Load())
	}

	// --help and invalid flags must not boot the app.
	booted := false
	spyBoot := func() (*axon.Application, error) {
		booted = true
		return localBoot()
	}
	if err := run(spyBoot, "seed", "--help"); err != nil {
		t.Fatalf("seed --help: %v", err)
	}
	if booted {
		t.Fatal("seed --help should not boot")
	}
	if err := run(spyBoot, "seed", "--bogus"); err == nil {
		t.Fatal("invalid flag should error")
	}
	if booted {
		t.Fatal("invalid flag should not boot")
	}

	// Unknown --only and boot errors propagate.
	if err := run(localBoot, "seed", "--only", "nope"); err == nil || !strings.Contains(err.Error(), "unknown seeder") {
		t.Fatalf("unknown only error = %v", err)
	}
	bootErr := func() (*axon.Application, error) { return nil, errors.New("boot boom") }
	if err := run(bootErr, "seed"); err == nil || !strings.Contains(err.Error(), "boot boom") {
		t.Fatalf("boot error = %v", err)
	}
}

func TestRunMigrateEnsuresDatabaseQueueTable(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "database", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "database", "migrations", "00001_create_probe.sql"),
		[]byte("-- +goose Up\nCREATE TABLE probe_items (id INTEGER PRIMARY KEY);\n-- +goose Down\nDROP TABLE probe_items;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	mgr, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main":  {Driver: "sqlite", Database: ":memory:"},
			"other": {Driver: "sqlite", Database: ":memory:"},
		},
	}, 0)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Validate(context.Background()); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	cfg := &config.Config{
		Queue: config.QueueConfig{
			Driver:   "database",
			Database: config.QueueDatabaseConfig{Table: "mig_queue_jobs"},
		},
		Cache: config.CacheConfig{
			Driver:   "database",
			Database: config.CacheDatabaseConfig{Table: "mig_cache_entries"},
		},
	}
	app := axon.NewApplication("test", "0.0.0")
	app.SetConfig(cfg)
	app.SetDatabase(mgr)
	if err := runMigrate(app, "", false); err != nil {
		t.Fatalf("runMigrate: %v", err)
	}
	if !app.DB().Migrator().HasTable("mig_queue_jobs") {
		t.Fatal("runMigrate did not ensure the database queue table")
	}
	if !app.DB().Migrator().HasTable("mig_cache_entries") {
		t.Fatal("runMigrate did not ensure the database cache table")
	}
	if !app.DB().Migrator().HasTable("probe_items") {
		t.Fatal("runMigrate did not apply migration file")
	}
	var statusOut bytes.Buffer
	if err := runMigrateStatus(app, "", &statusOut); err != nil {
		t.Fatalf("runMigrateStatus: %v", err)
	}
	if !strings.Contains(statusOut.String(), "00001_create_probe") || !strings.Contains(statusOut.String(), "ran") {
		t.Fatalf("migrate:status output = %q", statusOut.String())
	}
	if ran, err := runMigrateFresh(app, ""); err != nil || ran != 1 {
		t.Fatalf("runMigrateFresh = %d, %v; want 1", ran, err)
	}
	if !app.DB().Migrator().HasTable("probe_items") || !app.DB().Migrator().HasTable("mig_queue_jobs") || !app.DB().Migrator().HasTable("mig_cache_entries") {
		t.Fatal("migrate:fresh did not recreate migrations/framework tables")
	}
	// --connection must ensure framework tables on the selected connection.
	if err := runMigrate(app, "other", false); err != nil {
		t.Fatalf("runMigrate other: %v", err)
	}
	if !app.DB("other").Migrator().HasTable("mig_queue_jobs") ||
		!app.DB("other").Migrator().HasTable("mig_cache_entries") {
		t.Fatal("runMigrate other connection did not ensure framework tables")
	}
}

func writeTestMigration(t *testing.T, dir, file, up, down string) {
	t.Helper()
	body := "-- +goose Up\n" + up + "\n-- +goose Down\n" + down + "\n"
	if err := os.WriteFile(filepath.Join(dir, "database", "migrations", file), []byte(body), 0o644); err != nil {
		t.Fatalf("write migration %s: %v", file, err)
	}
}

func TestResolveMigrationsDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if got := resolveMigrationsDir(); got != defaultMigrationsDir {
		t.Fatalf("empty project resolveMigrationsDir = %q, want %q", got, defaultMigrationsDir)
	}
	if err := os.MkdirAll(filepath.Join(dir, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveMigrationsDir(); got != legacyMigrationsDir {
		t.Fatalf("legacy project resolveMigrationsDir = %q, want %q", got, legacyMigrationsDir)
	}
	if err := os.MkdirAll(filepath.Join(dir, "database", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveMigrationsDir(); got != defaultMigrationsDir {
		t.Fatalf("new+legacy project resolveMigrationsDir = %q, want %q", got, defaultMigrationsDir)
	}
}

func executeMigrateCommand(boot func() (*axon.Application, error), args ...string) (string, error) {
	var out bytes.Buffer
	root := &cobra.Command{Use: "axon", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.AddCommand(
		newMigrateCmd(boot),
		newMigrateRollbackCmd(boot),
		newMigrateStatusCmd(boot),
		newMigrateFreshCmd(boot),
	)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func newMigrateTestApp(t *testing.T, env string) *axon.Application {
	t.Helper()
	dir := t.TempDir()
	mgr, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main":  {Driver: "sqlite", Database: filepath.Join(dir, "main.db")},
			"other": {Driver: "sqlite", Database: filepath.Join(dir, "other.db")},
		},
	}, 0)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Validate(context.Background()); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	app := axon.NewApplication("test", "0.0.0")
	app.SetEnv(env)
	app.SetConfig(&config.Config{})
	app.SetDatabase(mgr)
	return app
}

func TestMigrateCommandsGuardsAndLazyBoot(t *testing.T) {
	prod := axon.NewApplication("test", "0.0.0")
	prod.SetEnv("production")
	prodBoot := func() (*axon.Application, error) { return prod, nil }
	for _, command := range []string{"migrate", "migrate:rollback", "migrate:fresh"} {
		_, err := executeMigrateCommand(prodBoot, command)
		if err == nil || !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), command) {
			t.Fatalf("%s production guard err = %v", command, err)
		}
	}

	// --help and invalid flags must not boot the application.
	for _, command := range []string{"migrate", "migrate:rollback", "migrate:status", "migrate:fresh"} {
		booted := false
		spy := func() (*axon.Application, error) {
			booted = true
			return prod, nil
		}
		if _, err := executeMigrateCommand(spy, command, "--help"); err != nil {
			t.Fatalf("%s --help: %v", command, err)
		}
		if booted {
			t.Fatalf("%s --help should not boot", command)
		}
		if _, err := executeMigrateCommand(spy, command, "--bogus"); err == nil {
			t.Fatalf("%s --bogus should error", command)
		}
		if booted {
			t.Fatalf("%s --bogus should not boot", command)
		}
	}
}

func TestMigrateCommandsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "database", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestMigration(t, dir, "00001_create_probe.sql",
		"CREATE TABLE probe_items (id INTEGER PRIMARY KEY);", "DROP TABLE probe_items;")
	t.Chdir(dir)

	app := newMigrateTestApp(t, "local")
	boot := func() (*axon.Application, error) { return app, nil }

	if _, err := executeMigrateCommand(boot, "migrate"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !app.DB().Migrator().HasTable("probe_items") {
		t.Fatal("migrate did not create probe_items")
	}

	writeTestMigration(t, dir, "00002_create_pending.sql",
		"CREATE TABLE pending_items (id INTEGER PRIMARY KEY);", "DROP TABLE pending_items;")
	out, err := executeMigrateCommand(boot, "migrate:status")
	if err != nil {
		t.Fatalf("migrate:status: %v", err)
	}
	if !strings.Contains(out, "Migration") || !strings.Contains(out, "Applied At") ||
		!strings.Contains(out, "ran") || !strings.Contains(out, "pending") {
		t.Fatalf("status output = %q", out)
	}
	if !regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}`).MatchString(out) {
		t.Fatalf("status output missing RFC3339 applied time: %q", out)
	}

	// Fresh on "other" applies both migrations there without touching main.
	if _, err := executeMigrateCommand(boot, "migrate:fresh", "--connection", "other"); err != nil {
		t.Fatalf("migrate:fresh other: %v", err)
	}
	if !app.DB("other").Migrator().HasTable("probe_items") ||
		!app.DB("other").Migrator().HasTable("pending_items") {
		t.Fatal("fresh on other did not apply migrations")
	}
	if app.DB().Migrator().HasTable("pending_items") {
		t.Fatal("fresh on other must not modify main connection")
	}
	out, err = executeMigrateCommand(boot, "migrate:status", "--connection", "other")
	if err != nil || !strings.Contains(out, "00002_create_pending.sql") || !strings.Contains(out, "ran") {
		t.Fatalf("status other = %q, %v", out, err)
	}

	// Rollback on "other" drops only the latest migration table.
	if _, err := executeMigrateCommand(boot, "migrate:rollback", "--connection", "other"); err != nil {
		t.Fatalf("migrate:rollback other: %v", err)
	}
	if app.DB("other").Migrator().HasTable("pending_items") ||
		!app.DB("other").Migrator().HasTable("probe_items") {
		t.Fatal("rollback on other did not roll back the latest migration")
	}

	// Fresh on main wipes rows and applies every migration.
	if err := app.DB().Exec("INSERT INTO probe_items (id) VALUES (99)").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := executeMigrateCommand(boot, "migrate:fresh"); err != nil {
		t.Fatalf("migrate:fresh: %v", err)
	}
	var rows int64
	if err := app.DB().Table("probe_items").Count(&rows).Error; err != nil || rows != 0 {
		t.Fatalf("probe_items rows after fresh = %d, %v", rows, err)
	}
	if !app.DB().Migrator().HasTable("pending_items") {
		t.Fatal("fresh did not apply pending migration")
	}

	// Unknown connection is rejected for every connection-aware command.
	for _, command := range []string{"migrate", "migrate:rollback", "migrate:status", "migrate:fresh"} {
		if _, err := executeMigrateCommand(boot, command, "--connection", "nope"); err == nil || !strings.Contains(err.Error(), "unknown connection") {
			t.Fatalf("%s unknown connection err = %v", command, err)
		}
	}

	// Status stays allowed in production; --force allows destructive commands.
	app.SetEnv("production")
	if _, err := executeMigrateCommand(boot, "migrate:status"); err != nil {
		t.Fatalf("status in production: %v", err)
	}
	if _, err := executeMigrateCommand(boot, "migrate:fresh"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("prod fresh without --force err = %v", err)
	}
	out, err = executeMigrateCommand(boot, "migrate:fresh", "--force")
	if err != nil || !strings.Contains(out, "2 migrations ran") {
		t.Fatalf("prod fresh --force = %q, %v", out, err)
	}

	// nil database manager reports database not available (not unknown connection).
	noDB := axon.NewApplication("test", "0.0.0")
	if _, err := executeMigrateCommand(func() (*axon.Application, error) { return noDB, nil }, "migrate:status", "--connection", "main"); err == nil || !strings.Contains(err.Error(), "database not available") {
		t.Fatalf("nil database manager err = %v", err)
	}
}

func TestMigrateProductionGuard(t *testing.T) {
	prod := axon.NewApplication("test", "0.0.0")
	prod.SetEnv("production")
	if err := guardProduction("migrate", prod, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("production guard err = %v", err)
	}
	if err := guardProduction("migrate", prod, true); err != nil {
		t.Fatalf("--force should allow: %v", err)
	}
	local := axon.NewApplication("test", "0.0.0")
	if err := guardProduction("migrate", local, false); err != nil {
		t.Fatalf("local should allow: %v", err)
	}
}

func keygenAssignments(t *testing.T, out string) (map[string]string, []string) {
	t.Helper()
	values := map[string]string{}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("malformed keygen line %q", line)
		}
		if _, dup := values[key]; dup {
			t.Fatalf("duplicate keygen key %q in %q", key, out)
		}
		values[key] = value
		order = append(order, key)
	}
	return values, order
}

func runKeygenAt(t *testing.T, path string) string {
	t.Helper()
	cmd := newKeygenCmd(func() string { return path })
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	return buf.String()
}

func writeKeygenConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestKeygenCmdFallbackWithoutConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	cmd := newKeygenCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	values, order := keygenAssignments(t, buf.String())
	if len(order) != 2 || order[0] != "AXON_APP_KEY" || order[1] != "AXON_JWT_GUARDS_DEFAULT_SECRET" {
		t.Fatalf("fallback keys = %v, output = %q", order, buf.String())
	}
	if !strings.HasPrefix(values["AXON_APP_KEY"], "base64:") || len(values["AXON_JWT_GUARDS_DEFAULT_SECRET"]) != 64 {
		t.Fatalf("fallback values = %v", values)
	}
}

func TestKeygenCmdShortPlaceholderNames(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${APP_KEY}"
[jwt.guards.default]
secret = "${JWT_SECRET}"
`)
	values, order := keygenAssignments(t, runKeygenAt(t, path))
	if len(order) != 2 || order[0] != "APP_KEY" || order[1] != "JWT_SECRET" {
		t.Fatalf("short keys = %v", order)
	}
	if !strings.HasPrefix(values["APP_KEY"], "base64:") || len(values["JWT_SECRET"]) != 64 {
		t.Fatalf("short values = %v", values)
	}
}

func TestKeygenCmdLegacyPlaceholderNames(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${AXON_APP_KEY}"
[jwt.guards.default]
secret = "${AXON_JWT_GUARDS_DEFAULT_SECRET}"
`)
	values, order := keygenAssignments(t, runKeygenAt(t, path))
	if len(order) != 2 || order[0] != "AXON_APP_KEY" || order[1] != "AXON_JWT_GUARDS_DEFAULT_SECRET" {
		t.Fatalf("legacy keys = %v", order)
	}
	if !strings.HasPrefix(values["AXON_APP_KEY"], "base64:") || len(values["AXON_JWT_GUARDS_DEFAULT_SECRET"]) != 64 {
		t.Fatalf("legacy values = %v", values)
	}
}

func TestKeygenCmdIgnoresCommentedLegacyPlaceholders(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${APP_KEY}"
# key = "${AXON_APP_KEY}"
[jwt.guards.default]
secret = "${JWT_SECRET}"
# secret = "${AXON_JWT_GUARDS_DEFAULT_SECRET}"
`)
	_, order := keygenAssignments(t, runKeygenAt(t, path))
	if len(order) != 2 || order[0] != "APP_KEY" || order[1] != "JWT_SECRET" {
		t.Fatalf("commented placeholders leaked into keygen keys: %v", order)
	}
}

func TestKeygenCmdMixedPlaceholders(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${APP_KEY}${AXON_APP_KEY}"
[jwt.guards.default]
secret = "${JWT_SECRET}${AXON_JWT_GUARDS_DEFAULT_SECRET}"
`)
	values, order := keygenAssignments(t, runKeygenAt(t, path))
	if len(order) != 4 {
		t.Fatalf("mixed keys = %v", order)
	}
	if values["APP_KEY"] != values["AXON_APP_KEY"] || values["APP_KEY"] == "" {
		t.Fatalf("mixed app keys differ: %v", values)
	}
	if values["JWT_SECRET"] != values["AXON_JWT_GUARDS_DEFAULT_SECRET"] || values["JWT_SECRET"] == "" {
		t.Fatalf("mixed jwt keys differ: %v", values)
	}
}

func TestKeygenCmdCustomPlaceholderNames(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${MY_APP_KEY}"
[jwt]
secret = "${MY_JWT_SECRET}"
`)
	_, order := keygenAssignments(t, runKeygenAt(t, path))
	if len(order) != 2 || order[0] != "MY_APP_KEY" || order[1] != "MY_JWT_SECRET" {
		t.Fatalf("custom keys = %v", order)
	}
}

func TestKeygenCmdUsesRootConfigFlag(t *testing.T) {
	path := writeKeygenConfig(t, `
[app]
key = "${APP_KEY}"
[jwt.guards.default]
secret = "${JWT_SECRET}"
`)
	root, err := NewRootCommand(Params{Name: "test"})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"key:generate", "--config", path})
	if err := root.Execute(); err != nil {
		t.Fatalf("root key:generate --config: %v", err)
	}
	_, order := keygenAssignments(t, buf.String())
	if len(order) != 2 || order[0] != "APP_KEY" || order[1] != "JWT_SECRET" {
		t.Fatalf("--config keygen keys = %v, output = %q", order, buf.String())
	}
}
