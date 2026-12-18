package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
