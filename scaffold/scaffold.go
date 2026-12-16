// Package scaffold embeds the project-skeleton templates used by `axon new`
// (and `axon make`). Templates are text/template files under templates/ with a
// .tmpl suffix; a dot- prefix on the base name maps to a leading dot in the
// output (dot-env.example → .env.example).
package scaffold

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed templates
var templatesFS embed.FS

// FrameworkVersion is the framework release the generated go.mod depends on.
const FrameworkVersion = "v0.1.0"

// templateData is the substitution context for every template file.
type templateData struct {
	Module           string
	AppName          string
	FrameworkVersion string
}

// emptyDirs are created so the project layout is ready on disk (git does not
// track empty directories).
var emptyDirs = []string{
	"internal/models",
	"internal/services",
	"internal/handlers",
	"database/factories",
	"database/seeders",
	"views",
	"migrations",
}

// DirName returns the directory name for a module path (its last segment).
func DirName(module string) string {
	parts := strings.Split(strings.TrimSuffix(module, "/"), "/")
	return parts[len(parts)-1]
}

// Templates lists the available skeleton templates (currently a single
// "default").
func Templates() []string { return []string{"default"} }

// Generate writes the project skeleton rooted at dir for the given module path.
func Generate(dir, module, appName string) error {
	if module == "" {
		return fmt.Errorf("scaffold: module path is empty")
	}
	if appName == "" {
		appName = DirName(module)
	}
	data := templateData{Module: module, AppName: appName, FrameworkVersion: FrameworkVersion}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, d := range emptyDirs {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			return err
		}
	}

	return fs.WalkDir(templatesFS, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == "templates/make" {
				return fs.SkipDir // make templates are consumed by Make, not Generate
			}
			return nil
		}
		rel := strings.TrimPrefix(p, "templates/")
		if !strings.HasSuffix(rel, ".tmpl") {
			return fmt.Errorf("scaffold: template %q missing .tmpl suffix", rel)
		}
		outRel := strings.TrimSuffix(rel, ".tmpl")
		if base, ok := strings.CutPrefix(path.Base(outRel), "dot-"); ok {
			outRel = path.Join(path.Dir(outRel), "."+base)
		}
		return render(p, filepath.Join(dir, filepath.FromSlash(outRel)), data)
	})
}

// render renders a template in memory (and gofmt's .go output in memory), then
// writes the result once — so a failed render/format never leaves a truncated
// or partial file at dst.
func render(src, dst string, data any) error {
	b, err := templatesFS.ReadFile(src)
	if err != nil {
		return err
	}
	tmpl, err := template.New(path.Base(src)).Parse(string(b))
	if err != nil {
		return fmt.Errorf("scaffold: parse %s: %w", src, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("scaffold: render %s: %w", src, err)
	}
	out := buf.Bytes()
	if strings.HasSuffix(dst, ".go") {
		if out, err = format.Source(out); err != nil {
			return fmt.Errorf("scaffold: gofmt %s: %w", src, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, out, 0o644)
}
