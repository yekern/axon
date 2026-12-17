// Package scaffold embeds the project-skeleton templates used by `axon new`
// (and `axon make`). Templates are text/template files under templates/ with a
// .tmpl suffix; a dot- prefix on the base name maps to a leading dot in the
// output (dot-env.example → .env.example).
package scaffold

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"
	"time"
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
	JWTSecret        string // random per-generation secret (never a fixed placeholder)
	AppKey           string // random per-generation app key (never a fixed placeholder)
}

// emptyDirs are created so the project layout is ready on disk (git does not
// track empty directories).
var emptyDirs = []string{
	"internal/models",
	"internal/services",
	"internal/handlers",
	"internal/notifications",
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
	appKey, err := generateAppKey()
	if err != nil {
		return fmt.Errorf("scaffold: app key: %w", err)
	}
	data := templateData{
		Module:           module,
		AppName:          appName,
		FrameworkVersion: FrameworkVersion,
		JWTSecret:        generateSecret(),
		AppKey:           appKey,
	}

	// Never overwrite an existing project: re-running new would clobber user
	// edits and rotate the keys in .env.
	if entries, rerr := os.ReadDir(dir); rerr == nil {
		if len(entries) > 0 {
			return fmt.Errorf("scaffold: target directory %q is not empty (refusing to overwrite)", dir)
		}
	} else if !os.IsNotExist(rerr) {
		return rerr
	}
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
func renderBytes(src, dst string, data any) ([]byte, error) {
	b, err := templatesFS.ReadFile(src)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(path.Base(src)).Parse(string(b))
	if err != nil {
		return nil, fmt.Errorf("scaffold: parse %s: %w", src, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("scaffold: render %s: %w", src, err)
	}
	out := buf.Bytes()
	if strings.HasSuffix(dst, ".go") {
		if out, err = format.Source(out); err != nil {
			return nil, fmt.Errorf("scaffold: gofmt %s: %w", src, err)
		}
	}
	return out, nil
}

func render(src, dst string, data any) error {
	out, err := renderBytes(src, dst, data)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if filepath.Base(dst) == ".env" {
		mode = 0o600
	}
	return atomicWrite(dst, out, mode)
}

// atomicWrite writes data to dst via a temp file + rename so a failed write
// (disk full, etc.) never leaves a truncated or partial destination.
func atomicWrite(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".axon-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// generateSecret returns a random 32-byte hex secret for the generated JWT
// guard, so a scaffolded app never ships with a fixed, repository-known secret.
func generateSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand is effectively infallible; fall back to a time-based value
		// only in the impossible case.
		return hex.EncodeToString([]byte(fmt.Sprintf("axon-%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(b)
}

// generateAppKey returns a random 32-byte base64 app key prefixed "base64:"
// (crypt.md: app.key), matching the key:generate output format. A rand failure
// is an error — never a predictable fallback key.
func generateAppKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "base64:" + base64.StdEncoding.EncodeToString(b), nil
}
