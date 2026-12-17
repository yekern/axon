package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

type mapSection struct {
	Headers map[string]string `mapstructure:"headers"`
	Tags    []string          `mapstructure:"tags"`
	At      time.Time         `mapstructure:"at"`
}

func TestEnvOverrideLiteralAndDurationPlaceholder(t *testing.T) {
	t.Setenv("HOME", "/home/expanded")
	t.Setenv("AXON_APP_NAME", "literal ${HOME} $HOME")
	t.Setenv("MY_TTL", "7m")
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[cache]\ndefault_ttl = \"${MY_TTL}\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.App.Name != "literal ${HOME} $HOME" {
		t.Fatalf("env value was rewritten: %q", cfg.App.Name)
	}
	if cfg.Cache.DefaultTTL != 7*time.Minute {
		t.Fatalf("duration placeholder = %v, want 7m", cfg.Cache.DefaultTTL)
	}
}

func TestJWTGuardEnvOverrides(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	t.Setenv("AXON_JWT_GUARDS_DEFAULT_ALGO", "HS512")
	t.Setenv("AXON_JWT_GUARDS_DEFAULT_TTL", "30m")
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[jwt.guards.default]\nsecret = \""+secret+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	g := cfg.JWT.Guards["default"]
	if g.Algo != "HS512" || g.TTL != "30m" {
		t.Fatalf("default guard env overrides = %+v", g)
	}

	// Env-only secret must also be discoverable without a [jwt.guards] table.
	path2 := filepath.Join(dir, "envonly.toml")
	if err := os.WriteFile(path2, []byte("[app]\nname = \"envjwt\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_JWT_GUARDS_DEFAULT_SECRET", secret)
	cfg2, err := config.Load(path2)
	if err != nil {
		t.Fatalf("Load env-only: %v", err)
	}
	if cfg2.JWT.Guards["default"].Secret != secret {
		t.Fatalf("env-only default guard = %+v", cfg2.JWT.Guards)
	}
}

func TestSectionValueCloningTimeAndHandleMismatch(t *testing.T) {
	section := config.NewSection("extras", mapSection{
		Headers: map[string]string{"X-Default": "one"},
		Tags:    []string{"a"},
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[extras]\nat = \"2026-01-02T03:04:05Z\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer cfg.Close()

	got, err := section.Get(cfg)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.At.UTC().Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("time.Time decode = %v", got.At)
	}
	if got.Headers["X-Default"] != "one" || !reflect.DeepEqual(got.Tags, []string{"a"}) {
		t.Fatalf("defaults = %+v", got)
	}

	// Mutating Defaults or a Get result must not touch the store.
	got.Headers["X-Default"] = "mutated"
	got.Tags[0] = "mutated"
	again, _ := section.Get(cfg)
	if again.Headers["X-Default"] != "one" || again.Tags[0] != "a" {
		t.Fatalf("Get result mutation leaked into store: %+v", again)
	}

	// Mutating Set input after Set must not mutate the stored value, and Get
	// must return a fresh copy.
	val := mapSection{Headers: map[string]string{"X-Set": "v"}, Tags: []string{"s"}}
	if err := section.Set(cfg, val); err != nil {
		t.Fatal(err)
	}
	val.Headers["X-Set"] = "outside"
	val.Tags[0] = "outside"
	stored, _ := section.Get(cfg)
	if stored.Headers["X-Set"] != "v" || stored.Tags[0] != "s" {
		t.Fatalf("Set input mutation leaked into store: %+v", stored)
	}

	type other struct {
		Value int `mapstructure:"value"`
	}
	wrong := config.NewSection("extras", other{})
	if _, err := wrong.Watch(cfg, func(config.SectionChange[other]) {}); err == nil {
		t.Fatal("Watch with mismatched section handle should fail")
	}
	if err := wrong.Set(cfg, other{Value: 1}); err == nil {
		t.Fatal("Set with mismatched section handle should fail")
	}
}

func TestRejectsUppercaseDynamicMapKeys(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want []string
	}{
		{
			name: "database connection",
			toml: "[database.connections.Main]\ndriver = \"sqlite\"\ndatabase = \":memory:\"\n",
			want: []string{"database.connections", "Main", "lowercase"},
		},
		{
			name: "storage disk",
			toml: "[storage.disks.Images]\ndriver = \"local\"\n",
			want: []string{"storage.disks", "Images", "lowercase"},
		},
		{
			name: "jwt guard",
			toml: "[jwt.guards.Admin]\nsecret = \"0123456789abcdef0123456789abcdef\"\n",
			want: []string{"jwt.guards", "Admin", "lowercase"},
		},
		{
			name: "connection params",
			toml: "[database.connections.main]\ndriver = \"mysql\"\n[database.connections.main.params]\nCharset = \"utf8mb4\"\n",
			want: []string{"database.connections.main.params", "Charset", "lowercase"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(path)
			if err == nil {
				t.Fatalf("Load succeeded with uppercase dynamic key; cfg=%+v", cfg)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want substring %q", err, want)
				}
			}
		})
	}
}

func TestLowercaseDynamicMapKeysAndNestedLookup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := `
[database]
default = "main"

[database.connections.main]
driver = "mysql"
host = "db.local"
database = "app"

[database.connections.main.params]
charset = "utf8mb4"
parse_time = "true"

[storage]
default = "images"

[storage.disks.images]
driver = "local"
path = "/images"

[jwt]
default = "api"

[jwt.guards.api]
secret = "0123456789abcdef0123456789abcdef"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load lowercase dynamic maps: %v", err)
	}
	conn, ok := cfg.Database.Connections["main"]
	if !ok || conn.Host != "db.local" || conn.Params["charset"] != "utf8mb4" || conn.Params["parse_time"] != "true" {
		t.Fatalf("connections.main = %+v (ok=%v)", conn, ok)
	}
	if cfg.Database.Connections["Main"].Host != "" {
		t.Fatal("unexpected synthesized uppercase connection key")
	}
	if _, ok := cfg.Storage.Disks["images"]; !ok {
		t.Fatalf("storage.disks = %+v", cfg.Storage.Disks)
	}
	if cfg.JWT.Guards["api"].Secret != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("jwt.guards = %+v", cfg.JWT.Guards)
	}
	if got := cfg.Cache.DefaultTTL; got != 5*time.Minute {
		t.Fatalf("default nested/config value changed: cache.default_ttl = %v", got)
	}
}

type unifiedPipelineSection struct {
	Driver  string               `mapstructure:"driver"`
	Token   string               `mapstructure:"token"`
	Timeout time.Duration        `mapstructure:"timeout"`
	Retry   unifiedPipelineRetry `mapstructure:"retry"`
	Labels  map[string]string    `mapstructure:"labels"`
}

type unifiedPipelineRetry struct {
	Max       int `mapstructure:"max"`
	BackoffMS int `mapstructure:"backoff_ms"`
}

type parallelPipelineSection struct {
	Label string `mapstructure:"label"`
}

func TestUnifiedPipelineBuiltinAndSectionSharePrecedenceSnapshot(t *testing.T) {
	t.Setenv("APP_NAME", "expanded-app")
	t.Setenv("DRIVER_SUFFIX", "v1")
	t.Setenv("UNIFIED_SECRET", "secret-expanded")
	t.Setenv("UNIFIED_TTL", "7s")
	t.Setenv("AXON_SERVER_PORT", "9191")
	t.Setenv("AXON_APP_URL", "literal-${APP_NAME}")
	t.Setenv("AXON_UNIFIED_RETRY_MAX", "8")

	section := config.NewSection("unified", unifiedPipelineSection{
		Driver: "default",
		Retry:  unifiedPipelineRetry{Max: 1, BackoffMS: 100},
		Labels: map[string]string{"DefaultKey": "kept"},
	})
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "config.toml")
	main := `[app]
name = "${APP_NAME}"
[server]
port = 8080
[unified]
driver = "toml-${DRIVER_SUFFIX}"
token = "${UNIFIED_SECRET}"
timeout = "${UNIFIED_TTL}"
[unified.retry]
max = 2
[unified.labels]
MixedKey = "preserved"
`
	if err := os.WriteFile(mainPath, []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "unified.toml"), []byte("driver = \"file-${DRIVER_SUFFIX}\"\n[retry]\nmax = 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(mainPath, config.WithSections(section))
	if err != nil {
		t.Fatalf("Load unified pipeline: %v", err)
	}
	defer cfg.Close()
	if cfg.App.Name != "expanded-app" {
		t.Fatalf("TOML placeholder app.name = %q", cfg.App.Name)
	}
	if cfg.App.URL != "literal-${APP_NAME}" {
		t.Fatalf("env literal app.url = %q", cfg.App.URL)
	}
	if cfg.Server.Port != 9191 {
		t.Fatalf("env override server.port = %d, want 9191", cfg.Server.Port)
	}
	got, err := section.Get(cfg)
	if err != nil {
		t.Fatalf("section.Get: %v", err)
	}
	if got.Driver != "file-v1" || got.Token != "secret-expanded" || got.Timeout != 7*time.Second {
		t.Fatalf("section values = %+v", got)
	}
	if got.Retry.Max != 8 || got.Retry.BackoffMS != 100 {
		t.Fatalf("section env/file/default retry = %+v, want max=8 backoff=100", got.Retry)
	}
	if got.Labels["MixedKey"] != "preserved" || got.Labels["DefaultKey"] != "kept" {
		t.Fatalf("section map keys/defaults not preserved: %+v", got.Labels)
	}
}

func TestUnifiedPipelineConcurrentLoadsStayIsolated(t *testing.T) {
	const workers = 12
	section := config.NewSection("parallel", parallelPipelineSection{Label: "default"})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			content := fmt.Sprintf("[server]\nport = %d\n[parallel]\nlabel = \"cfg-%d\"\n", 9000+i, i)
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				errCh <- err
				return
			}
			cfg, err := config.Load(path, config.WithSections(section))
			if err != nil {
				errCh <- fmt.Errorf("worker %d Load: %w", i, err)
				return
			}
			defer cfg.Close()
			got, err := section.Get(cfg)
			if err != nil {
				errCh <- fmt.Errorf("worker %d section: %w", i, err)
				return
			}
			if cfg.Server.Port != 9000+i || got.Label != "cfg-"+strconv.Itoa(i) {
				errCh <- fmt.Errorf("worker %d got port=%d label=%q", i, cfg.Server.Port, got.Label)
				return
			}
			if err := section.Set(cfg, parallelPipelineSection{Label: "mutated-" + strconv.Itoa(i)}); err != nil {
				errCh <- fmt.Errorf("worker %d Set: %w", i, err)
				return
			}
			again, _ := section.Get(cfg)
			if again.Label != "mutated-"+strconv.Itoa(i) {
				errCh <- fmt.Errorf("worker %d runtime override = %q", i, again.Label)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}
