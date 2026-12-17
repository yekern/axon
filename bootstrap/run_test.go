package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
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

func TestNewRootCommandSubcommands(t *testing.T) {
	root, err := NewRootCommand(Options{Name: "test", Version: "0.0.0"})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"serve", "migrate", "migrate:rollback", "routes:list", "key:generate", "seed"} {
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
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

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
	// --connection must ensure framework tables on the selected connection.
	if err := runMigrate(app, "other", false); err != nil {
		t.Fatalf("runMigrate other: %v", err)
	}
	if !app.DB("other").Migrator().HasTable("mig_queue_jobs") ||
		!app.DB("other").Migrator().HasTable("mig_cache_entries") {
		t.Fatal("runMigrate other connection did not ensure framework tables")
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
	if !strings.Contains(out, "app.key = base64:") || !strings.Contains(out, "jwt.secret = ") {
		t.Fatalf("unexpected keygen output: %q", out)
	}
}
