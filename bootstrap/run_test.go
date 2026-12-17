package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yekern/axon"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/seed"
)

type testSeedFunc func(context.Context) error

func (f testSeedFunc) Run(ctx context.Context) error { return f(ctx) }

func TestCLIMinimalBootWorksWithoutRedis(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir(filepath.Join(dir, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestMigration(t, dir, "00001_create_cli_probe.sql",
		"CREATE TABLE cli_probe (id INTEGER PRIMARY KEY);", "DROP TABLE cli_probe;")
	dbPath := filepath.Join(dir, "cli.db")
	redisAddr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	cfgPath := filepath.Join(dir, "config.toml")
	toml := fmt.Sprintf(`
[app]
name = "cli"
env = "local"
key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[database]
default = "main"

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[cron]
enabled = false
`, dbPath, redisAddr)
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	var providerDB *gorm.DB
	providers := []axon.Provider{func(a *axon.Application) error {
		if a.DB() == nil {
			return errors.New("minimal boot did not construct database")
		}
		if a.Router() == nil || a.EventDispatcher() == nil || a.Cron() == nil || a.Cache() == nil {
			return errors.New("minimal boot missing provider scaffold")
		}
		providerDB = a.DB()
		a.Router().GET("/cli-probe", func(c *router.Context) { c.String(200, "ok") }).Name("cli.probe")
		return nil
	}}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		root, err := NewRootCommand(Options{
			Name: "cli", Version: "0.0.0", ConfigPath: cfgPath, Providers: providers,
		})
		if err != nil {
			return "", err
		}
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		err = root.Execute()
		return out.String(), err
	}

	if _, err := run("migrate"); err != nil {
		t.Fatalf("migrate with Redis unavailable: %v", err)
	}
	mgr, err := database.NewManager(config.DatabaseConfig{
		Default: "main",
		Connections: map[string]config.DatabaseConnection{
			"main": {Driver: "sqlite", Database: dbPath},
		},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mgr.Close() }()
	if err := mgr.Validate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !mgr.DB("main").Migrator().HasTable("cli_probe") {
		t.Fatal("migrate did not apply migration with minimal boot")
	}

	seederName := fmt.Sprintf("cli-probe-%d", time.Now().UnixNano())
	var seeded atomic.Bool
	seed.Register(seederName, testSeedFunc(func(ctx context.Context) error {
		if providerDB == nil {
			return errors.New("provider did not receive database during minimal boot")
		}
		if err := providerDB.WithContext(ctx).Exec("CREATE TABLE IF NOT EXISTS cli_seed_probe (id INTEGER)").Error; err != nil {
			return err
		}
		seeded.Store(true)
		return nil
	}))
	if _, err := run("seed", "--only", seederName); err != nil {
		t.Fatalf("seed with Redis unavailable: %v", err)
	}
	if !seeded.Load() {
		t.Fatal("seed command did not execute registered seeder")
	}
	if !mgr.DB("main").Migrator().HasTable("cli_seed_probe") {
		t.Fatal("seeder did not use provider-injected database")
	}

	out, err := run("routes:list")
	if err != nil {
		t.Fatalf("routes:list with Redis unavailable: %v", err)
	}
	if !strings.Contains(out, "/cli-probe") || !strings.Contains(out, "name=cli.probe") {
		t.Fatalf("routes:list output = %q", out)
	}

	// serve still uses the full boot profile and must contact Redis.
	if _, err := run("serve"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "redis") {
		t.Fatalf("serve with Redis unavailable = %v, want redis error", err)
	}
}

func TestGenerateKeys(t *testing.T) {
	appKey, err := generateAppKey()
	if err != nil {
		t.Fatalf("generateAppKey: %v", err)
	}
	if !strings.HasPrefix(appKey, "base64:") {
		t.Fatalf("app.key missing base64 prefix: %q", appKey)
	}
	secret, err := generateSecret()
	if err != nil {
		t.Fatalf("generateSecret: %v", err)
	}
	if len(secret) < 32 {
		t.Fatalf("jwt.secret too short: %d", len(secret))
	}
}

type testCommandProvider struct {
	register func(root *cobra.Command, boot func() (*axon.Application, error)) error
}

func (p testCommandProvider) Register(root *cobra.Command, boot func() (*axon.Application, error)) error {
	return p.register(root, boot)
}

func TestBusinessCommandTeardown(t *testing.T) {
	closed := false
	cp := testCommandProvider{
		register: func(root *cobra.Command, boot func() (*axon.Application, error)) error {
			parent := &cobra.Command{Use: "parent"}
			parent.AddCommand(&cobra.Command{
				Use: "probe",
				RunE: func(cmd *cobra.Command, args []string) error {
					OnClose(func() { closed = true })
					return errors.New("boom")
				},
			})
			root.AddCommand(parent)
			return nil
		},
	}
	root, err := NewRootCommand(Options{
		Name:     "test",
		Version:  "0.0.0",
		Commands: []axon.CommandProvider{cp},
	})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	root.SetArgs([]string{"parent", "probe"})
	if err := root.Execute(); err == nil || err.Error() != "boom" {
		t.Fatalf("Execute error = %v, want boom", err)
	}
	if !closed {
		t.Fatal("business command did not run shutdown hooks on return/error")
	}
}

func TestBusinessCommandTeardownUnderExistingParent(t *testing.T) {
	closed := false
	cp := testCommandProvider{
		register: func(root *cobra.Command, boot func() (*axon.Application, error)) error {
			var parent *cobra.Command
			for _, c := range root.Commands() {
				if c.Name() == "migrate" {
					parent = c
					break
				}
			}
			if parent == nil {
				return errors.New("built-in migrate command not found")
			}
			parent.AddCommand(&cobra.Command{
				Use: "probe",
				RunE: func(cmd *cobra.Command, args []string) error {
					OnClose(func() { closed = true })
					return errors.New("boom")
				},
			})
			return nil
		},
	}
	root, err := NewRootCommand(Options{
		Name:     "test",
		Version:  "0.0.0",
		Commands: []axon.CommandProvider{cp},
	})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	root.SetArgs([]string{"migrate", "probe"})
	if err := root.Execute(); err == nil || err.Error() != "boom" {
		t.Fatalf("Execute error = %v, want boom", err)
	}
	if !closed {
		t.Fatal("subcommand under existing parent did not run shutdown hooks")
	}
}

func TestNewRootCommandSubcommands(t *testing.T) {
	root, err := NewRootCommand(Options{Name: "test", Version: "0.0.0"})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"serve", "migrate", "migrate:rollback", "migrate:status", "migrate:fresh", "routes:list", "docs:generate", "key:generate", "seed"} {
		if !names[want] {
			t.Fatalf("missing subcommand %q", want)
		}
	}
}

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
	if err := os.Mkdir(filepath.Join(dir, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "migrations", "00001_create_probe.sql"),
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
	if err := os.WriteFile(filepath.Join(dir, "migrations", file), []byte(body), 0o644); err != nil {
		t.Fatalf("write migration %s: %v", file, err)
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
	if err := os.Mkdir(filepath.Join(dir, "migrations"), 0o755); err != nil {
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

func TestKeygenCmdStandalone(t *testing.T) {
	cmd := newKeygenCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "AXON_APP_KEY=base64:") || !strings.Contains(out, "AXON_JWT_GUARDS_DEFAULT_SECRET=") {
		t.Fatalf("unexpected keygen output: %q", out)
	}
}
