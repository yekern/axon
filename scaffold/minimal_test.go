package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
)

func TestGenerateMinimalTemplate(t *testing.T) {
	templates := Templates()
	foundDefault, foundMinimal := false, false
	for _, name := range templates {
		switch name {
		case TemplateName:
			foundDefault = true
		case MinimalTemplateName:
			foundMinimal = true
		}
	}
	if !foundDefault || !foundMinimal {
		t.Fatalf("Templates() = %v, want default and minimal", templates)
	}

	dir := filepath.Join(t.TempDir(), "mini")
	if err := GenerateMinimal(dir, "example.com/mini", ""); err != nil {
		t.Fatalf("GenerateMinimal: %v", err)
	}
	for _, p := range []string{"go.mod", "main.go", "config.toml", ".gitignore", ".env.example", "README.md", "AGENTS.md", MetadataFile} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Fatalf("minimal project missing %s: %v", p, err)
		}
	}
	assertGeneratedGitignore(t, dir)
	cfgSrc, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`name = "mini"`, `${APP_ENV:-local}`, `${SERVER_HOST:-0.0.0.0}`, `${SERVER_PORT:-8080}`, `${LOG_LEVEL:-info}`} {
		if !strings.Contains(string(cfgSrc), want) {
			t.Fatalf("minimal config.toml missing %q:\n%s", want, cfgSrc)
		}
	}
	envExample, err := os.ReadFile(filepath.Join(dir, ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\nAPP_ENV=local\n", "\n# SERVER_HOST=0.0.0.0\n", "\n# SERVER_PORT=8080\n", "\n# LOG_LEVEL=info\n"} {
		if !strings.Contains(string(envExample), want) {
			t.Fatalf("minimal .env.example missing %q:\n%s", want, envExample)
		}
	}
	if strings.Contains(string(envExample), "APP_NAME") {
		t.Fatalf("minimal .env.example should not advertise unwired APP_NAME:\n%s", envExample)
	}
	t.Chdir(dir)
	clearTestEnv(t,
		"APP_ENV", "SERVER_HOST", "SERVER_PORT", "LOG_LEVEL", "LOG_FORMAT", "LOG_OUTPUT",
		"AXON_APP_ENV", "AXON_SERVER_HOST", "AXON_SERVER_PORT", "AXON_LOG_LEVEL", "AXON_LOG_FORMAT", "AXON_LOG_OUTPUT",
	)
	defaults, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("minimal config.Load defaults: %v", err)
	}
	if defaults.App.Name != "mini" || defaults.App.Env != "local" || defaults.Server.Host != "0.0.0.0" || defaults.Server.Port != 8080 || defaults.Log.Level != "info" {
		t.Fatalf("minimal defaults = app=%+v server=%+v log=%+v", defaults.App, defaults.Server, defaults.Log)
	}
	t.Setenv("APP_ENV", "dev")
	t.Setenv("SERVER_HOST", "127.0.0.1")
	t.Setenv("SERVER_PORT", "9999")
	t.Setenv("LOG_LEVEL", "debug")
	overridden, err := config.Load("config.toml")
	if err != nil {
		t.Fatalf("minimal config.Load overrides: %v", err)
	}
	if overridden.App.Env != "dev" || overridden.Server.Host != "127.0.0.1" || overridden.Server.Port != 9999 || overridden.Log.Level != "debug" {
		t.Fatalf("minimal overrides = app=%+v server=%+v log=%+v", overridden.App, overridden.Server, overridden.Log)
	}
	mainSrc, err := os.ReadFile(filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"github.com/yekern/axon/minimal"`, "minimal.Run", "/api/ping", `var version = "0.1.0"`, "Version: version"} {
		if !strings.Contains(string(mainSrc), want) {
			t.Fatalf("minimal main.go missing %q:\n%s", want, mainSrc)
		}
	}
	if strings.Contains(string(mainSrc), "bootstrap.Run") {
		t.Fatal("minimal main.go should not use full bootstrap")
	}
	meta, err := ReadMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Template != MinimalTemplateName || meta.TemplateVersion != MinimalTemplateVersion || meta.AppName != "mini" {
		t.Fatalf("minimal metadata = %+v", meta)
	}
	if err := GenerateMinimal(dir, "example.com/mini", ""); err == nil {
		t.Fatal("GenerateMinimal should refuse non-empty target")
	}
}
