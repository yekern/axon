package scaffold

import (
	"bytes"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"
)

func renderTemplateTree(templateFS fs.FS, templateRoot, tmpDir string, data templateData, renderFn func(src, dst string, data any) error) error {
	return fs.WalkDir(templateFS, templateRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == templateRoot+"/make" {
				return fs.SkipDir // make templates are consumed by Make, not Generate
			}
			return nil
		}
		rel := strings.TrimPrefix(p, templateRoot+"/")
		if !strings.HasSuffix(rel, ".tmpl") {
			return fmt.Errorf("scaffold: template %q missing .tmpl suffix", rel)
		}
		outRel := strings.TrimSuffix(rel, ".tmpl")
		if base, ok := strings.CutPrefix(path.Base(outRel), "dot-"); ok {
			outRel = path.Join(path.Dir(outRel), "."+base)
		}
		return renderFn(p, filepath.Join(tmpDir, filepath.FromSlash(outRel)), data)
	})
}

// render renders a template in memory (and gofmt's .go output in memory), then
// writes the result once — so a failed render/format never leaves a truncated
// or partial file at dst.
func renderBytes(src, dst string, data any) ([]byte, error) {
	return renderBytesFS(templatesFS, src, dst, data)
}

func renderBytesFS(templateFS fs.FS, src, dst string, data any) ([]byte, error) {
	b, err := fs.ReadFile(templateFS, src)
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
	return renderFS(templatesFS, src, dst, data)
}

func renderFS(templateFS fs.FS, src, dst string, data any) error {
	out, err := renderBytesFS(templateFS, src, dst, data)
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
