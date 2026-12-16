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
}
