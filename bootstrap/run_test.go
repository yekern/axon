package bootstrap_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/seed"
)

func cliFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func writeTestMigration(t *testing.T, dir, file, up, down string) {
	t.Helper()
	body := "-- +goose Up\n" + up + "\n-- +goose Down\n" + down + "\n"
	if err := os.WriteFile(filepath.Join(dir, "database", "migrations", file), []byte(body), 0o644); err != nil {
		t.Fatalf("write migration %s: %v", file, err)
	}
}

type testSeedFunc func(context.Context) error

func (f testSeedFunc) Run(ctx context.Context) error { return f(ctx) }

func TestCLIMinimalBootWorksWithoutRedis(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "database", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestMigration(t, dir, "00001_create_cli_probe.sql",
		"CREATE TABLE cli_probe (id INTEGER PRIMARY KEY);", "DROP TABLE cli_probe;")
	dbPath := filepath.Join(dir, "cli.db")
	redisAddr := fmt.Sprintf("127.0.0.1:%d", cliFreePort(t))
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
		root, err := bootstrap.NewRootCommand(bootstrap.Options{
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
					bootstrap.OnClose(func() { closed = true })
					return errors.New("boom")
				},
			})
			root.AddCommand(parent)
			return nil
		},
	}
	root, err := bootstrap.NewRootCommand(bootstrap.Options{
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
					bootstrap.OnClose(func() { closed = true })
					return errors.New("boom")
				},
			})
			return nil
		},
	}
	root, err := bootstrap.NewRootCommand(bootstrap.Options{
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
	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "test", Version: "0.0.0"})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"serve", "migrate", "migrate:rollback", "migrate:status", "migrate:fresh", "routes:list", "docs:generate", "key:generate", "seed", "version"} {
		if !names[want] {
			t.Fatalf("missing subcommand %q", want)
		}
	}
}

func TestNewRootCommandVersion(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"version"}} {
		root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "demo", Version: "1.2.3"})
		if err != nil {
			t.Fatalf("NewRootCommand: %v", err)
		}
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if got := strings.TrimSpace(out.String()); got != "demo version 1.2.3" {
			t.Fatalf("%v output = %q, want %q", args, got, "demo version 1.2.3")
		}
	}
}
