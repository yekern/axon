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
		"app/providers.go", "app/middleware.go", "app/configure.go",
		"app/console/hello.go",
		"app/routes/routes.go", "app/routes/web.go", "app/routes/api.go",
		"internal/handlers/home.go", "internal/handlers/ping.go",
		"internal/services/greeter.go",
		"public/robots.txt", "locales/zh.toml", "locales/en.toml",
		"database/factories", "database/seeders", "internal/models",
		"database/factories/factories.go", "database/seeders/seeders.go",
		"migrations", "views", "views/home.html",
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
	// app/providers.go links factories/seeders and wires the route package.
	b, _ = os.ReadFile(filepath.Join(dir, "app/providers.go"))
	providers := string(b)
	for _, want := range []string{
		`appconsole "example.com/demo/app/console"`,
		`appconsole.NewHello()`,
		`approutes "example.com/demo/app/routes"`,
		`_ "example.com/demo/database/factories"`,
		`_ "example.com/demo/database/seeders"`,
		`approutes.Register(r)`,
	} {
		if !strings.Contains(providers, want) {
			t.Errorf("app/providers.go missing %q:\n%s", want, providers)
		}
	}

	// Routes are split into a package with web/api files; the old single file is gone.
	if _, err := os.Stat(filepath.Join(dir, "app/routes.go")); !os.IsNotExist(err) {
		t.Errorf("old single-file app/routes.go should not be generated: %v", err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/routes.go"))
	if !strings.Contains(string(b), "registerWeb(r)") || !strings.Contains(string(b), "registerAPI(r)") {
		t.Errorf("routes.go missing group registration:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/api.go"))
	if !strings.Contains(string(b), `api.GET("/ping", ping.Ping)`) || !strings.Contains(string(b), `api.POST("/echo", ping.Echo).NoCSRF()`) {
		t.Errorf("api.go missing starter routes:\n%s", b)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "app/routes/web.go"))
	if !strings.Contains(string(b), `handlers.NewHomeHandler()`) || !strings.Contains(string(b), `r.GET("/", home.Index)`) {
		t.Errorf("web.go missing home route:\n%s", b)
	}

	// Starter console command registers on the root command with lazy boot.
	b, _ = os.ReadFile(filepath.Join(dir, "app/console/hello.go"))
	consoleCmd := string(b)
	for _, want := range []string{"package console", "func NewHello()", "Register(root *cobra.Command, boot func() (*axon.Application, error)) error", "boot()"} {
		if !strings.Contains(consoleCmd, want) {
			t.Errorf("hello command missing %q:\n%s", want, consoleCmd)
		}
	}

	// Starter handlers/service compile as a coherent example.
	b, _ = os.ReadFile(filepath.Join(dir, "internal/handlers/ping.go"))
	if !strings.Contains(string(b), "BindAndValidate") || !strings.Contains(string(b), "NewPingHandler(greeter *services.Greeter)") {
		t.Errorf("ping handler missing validation/service injection example:\n%s", b)
	}

	// The starter view must keep its template actions (not be eaten by the
	// scaffold renderer's own text/template pass).
	b, _ = os.ReadFile(filepath.Join(dir, "views/home.html"))
	view := string(b)
	for _, want := range []string{`{{define "content"}}`, `{{t "welcome"}}`} {
		if !strings.Contains(view, want) {
			t.Errorf("views/home.html missing %q:\n%s", want, view)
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
