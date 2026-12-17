package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirName(t *testing.T) {
	if got := DirName("example.com/demo"); got != "demo" {
		t.Fatalf("DirName = %q, want demo", got)
	}
	if got := DirName("example.com/a/b/c"); got != "c" {
		t.Fatalf("DirName = %q, want c", got)
	}
}

func TestGenerate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	for _, p := range []string{
		"go.mod", "main.go", "config.toml", ".env.example", ".gitignore",
		"app/providers.go", "app/routes.go", "app/middleware.go", "app/configure.go",
		"public/robots.txt", "locales/zh.toml", "locales/en.toml",
		"database/factories", "database/seeders", "internal/models",
		"database/factories/factories.go", "database/seeders/seeders.go",
		"migrations", "views",
	} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}

	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gomod := string(b)
	for _, want := range []string{"module example.com/demo", "gofakeit", "lancet", "github.com/yekern/axon"} {
		if !strings.Contains(gomod, want) {
			t.Errorf("go.mod missing %q:\n%s", want, gomod)
		}
	}

	// main.go imports the generated module's app package.
	b, _ = os.ReadFile(filepath.Join(dir, "main.go"))
	if !strings.Contains(string(b), `"example.com/demo/app"`) {
		t.Errorf("main.go missing module import: %s", b)
	}
	// app/providers.go links factories/seeders so their init() registrations run.
	b, _ = os.ReadFile(filepath.Join(dir, "app/providers.go"))
	for _, want := range []string{
		`_ "example.com/demo/database/factories"`,
		`_ "example.com/demo/database/seeders"`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("app/providers.go missing %q:\n%s", want, b)
		}
	}

	// secrets live in the gitignored .env, not the tracked config.toml
	b, _ = os.ReadFile(filepath.Join(dir, "config.toml"))
	cfg := string(b)
	if !strings.Contains(cfg, `key = "${AXON_APP_KEY}"`) || !strings.Contains(cfg, `secret = "${AXON_JWT_GUARDS_DEFAULT_SECRET}"`) {
		t.Errorf("config.toml must reference secrets via env placeholders:\n%s", cfg)
	}
	env, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("missing .env: %v", err)
	}
	for _, want := range []string{"AXON_APP_KEY=base64:", "AXON_JWT_GUARDS_DEFAULT_SECRET="} {
		if !strings.Contains(string(env), want) {
			t.Errorf(".env missing %q:\n%s", want, env)
		}
	}
}
