// Package vite integrates a Vite frontend build with server-side templates:
// hot-file detection for dev-server asset tags and manifest-based hashed tags
// with dependency-graph resolution for production - vite.md.
package vite

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// Vite resolves asset tags for a Vite public/build directory layout.
type Vite struct {
	publicDir string
	buildDir  string
	hotFile   string

	mu           sync.Mutex
	manifestPath string
	manifestSize int64
	manifestMod  time.Time
	manifest     map[string]manifestEntry
}

type manifestEntry struct {
	File           string   `json:"file"`
	Src            string   `json:"src"`
	Name           string   `json:"name"`
	IsEntry        bool     `json:"isEntry"`
	IsDynamicEntry bool     `json:"isDynamicEntry"`
	CSS            []string `json:"css"`
	Assets         []string `json:"assets"`
	Imports        []string `json:"imports"`
	DynamicImports []string `json:"dynamicImports"`
}

// New builds a Vite asset resolver from cfg, applying the documented defaults
// (public_dir ./public, build_dir build, hot_file hot).
func New(cfg config.ViteConfig) *Vite {
	publicDir := strings.TrimSpace(cfg.PublicDir)
	if publicDir == "" {
		publicDir = "./public"
	}
	buildDir := strings.TrimSpace(cfg.BuildDir)
	if buildDir == "" {
		buildDir = "build"
	}
	hotFile := strings.TrimSpace(cfg.HotFile)
	if hotFile == "" {
		hotFile = "hot"
	}
	return &Vite{publicDir: publicDir, buildDir: buildDir, hotFile: hotFile}
}

// IsHot reports whether the Vite dev server hot file exists under publicDir
// (public/hot by default), meaning dev-server asset tags should be emitted.
func (v *Vite) IsHot() bool {
	if v == nil {
		return false
	}
	info, err := os.Stat(filepath.Join(v.publicDir, v.hotFile))
	return err == nil && !info.IsDir()
}

// Tags returns the HTML asset tags for the given Vite entry points. In dev
// mode (hot file present) it injects @vite/client plus dev-server scripts/
// stylesheet links; otherwise it resolves hashed files and the import
// dependency graph from the Vite manifest. On manifest errors it logs and
// returns empty HTML rather than panicking inside template execution.
func (v *Vite) Tags(entries ...string) template.HTML {
	if v == nil {
		return ""
	}
	if v.IsHot() {
		return v.hotTags(entries)
	}
	out, err := v.prodTags(entries)
	if err != nil {
		logger.Error("vite: build asset tags", zap.Error(err))
		return ""
	}
	return out
}

func (v *Vite) hotPath() string {
	return filepath.Join(v.publicDir, v.hotFile)
}

func (v *Vite) devServerURL() string {
	data, err := os.ReadFile(v.hotPath())
	if err != nil {
		return "http://localhost:5173"
	}
	u := strings.TrimSpace(string(data))
	u = strings.TrimRight(u, "/")
	if u == "" {
		return "http://localhost:5173"
	}
	return u
}

func (v *Vite) hotTags(entries []string) template.HTML {
	base := v.devServerURL()
	lines := []string{
		fmt.Sprintf(`<script type="module" src="%s"></script>`, html.EscapeString(joinDevURL(base, "@vite/client"))),
	}
	seen := make(map[string]bool, len(entries))
	for _, raw := range entries {
		entry := strings.TrimLeft(strings.TrimSpace(raw), "/")
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		u := joinDevURL(base, entry)
		if isCSSFile(entry) {
			lines = append(lines, fmt.Sprintf(`<link rel="stylesheet" href="%s">`, html.EscapeString(u)))
		} else {
			lines = append(lines, fmt.Sprintf(`<script type="module" src="%s"></script>`, html.EscapeString(u)))
		}
	}
	return template.HTML(strings.Join(lines, "\n"))
}

func joinDevURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	path = strings.TrimLeft(path, "/")
	if path == "" {
		return base
	}
	return base + "/" + path
}

func (v *Vite) prodTags(entries []string) (template.HTML, error) {
	manifest, err := v.loadManifest()
	if err != nil {
		return "", err
	}
	var (
		lines       []string
		seenCSS     = map[string]bool{}
		seenPreload = map[string]bool{}
		seenScript  = map[string]bool{}
		seenEntry   = map[string]bool{}
	)
	addCSS := func(file string) {
		if file == "" || seenCSS[file] {
			return
		}
		seenCSS[file] = true
		lines = append(lines, fmt.Sprintf(`<link rel="stylesheet" href="%s">`, html.EscapeString(v.assetURL(file))))
	}
	addPreload := func(file string) {
		if file == "" || isCSSFile(file) || seenPreload[file] {
			return
		}
		seenPreload[file] = true
		lines = append(lines, fmt.Sprintf(`<link rel="modulepreload" href="%s">`, html.EscapeString(v.assetURL(file))))
	}
	var walkImports func(key string, visited map[string]bool) error
	walkImports = func(key string, visited map[string]bool) error {
		if visited[key] {
			return nil
		}
		visited[key] = true
		chunk, ok := manifestEntryFor(manifest, key)
		if !ok {
			return fmt.Errorf("vite: import %q not found in manifest", key)
		}
		for _, css := range chunk.CSS {
			addCSS(css)
		}
		if isCSSFile(chunk.File) {
			addCSS(chunk.File)
		} else {
			addPreload(chunk.File)
		}
		for _, imp := range chunk.Imports {
			if err := walkImports(imp, visited); err != nil {
				return err
			}
		}
		return nil
	}

	for _, raw := range entries {
		entry := strings.TrimSpace(raw)
		key := strings.TrimLeft(entry, "/")
		if key == "" || seenEntry[key] {
			continue
		}
		seenEntry[key] = true
		chunk, ok := manifestEntryFor(manifest, entry)
		if !ok {
			return "", fmt.Errorf("vite: entry %q not found in manifest", entry)
		}
		if chunk.File == "" {
			return "", fmt.Errorf("vite: entry %q has no file in manifest", entry)
		}
		for _, css := range chunk.CSS {
			addCSS(css)
		}
		if isCSSFile(chunk.File) {
			addCSS(chunk.File)
			continue
		}
		visited := map[string]bool{
			entry:                              true,
			strings.TrimPrefix(entry, "/"):     true,
			"/" + strings.TrimLeft(entry, "/"): true,
		}
		for _, imp := range chunk.Imports {
			if err := walkImports(imp, visited); err != nil {
				return "", err
			}
		}
		if !seenScript[chunk.File] {
			seenScript[chunk.File] = true
			lines = append(lines, fmt.Sprintf(`<script type="module" src="%s"></script>`, html.EscapeString(v.assetURL(chunk.File))))
		}
	}
	return template.HTML(strings.Join(lines, "\n")), nil
}

func manifestEntryFor(manifest map[string]manifestEntry, key string) (manifestEntry, bool) {
	if e, ok := manifest[key]; ok {
		return e, true
	}
	trimmed := strings.TrimPrefix(key, "/")
	if e, ok := manifest[trimmed]; ok {
		return e, true
	}
	if e, ok := manifest["/"+strings.TrimLeft(key, "/")]; ok {
		return e, true
	}
	return manifestEntry{}, false
}

func (v *Vite) loadManifest() (map[string]manifestEntry, error) {
	paths := []string{
		filepath.Join(v.publicDir, v.buildDir, ".vite", "manifest.json"),
		filepath.Join(v.publicDir, v.buildDir, "manifest.json"),
	}
	var (
		path string
		info os.FileInfo
	)
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err == nil && !fi.IsDir() {
			path, info = p, fi
			break
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("vite: stat manifest %q: %w", p, err)
		}
	}
	if path == "" {
		return nil, fmt.Errorf("vite: manifest not found (looked for %s)", strings.Join(paths, ", "))
	}

	v.mu.Lock()
	if v.manifest != nil && v.manifestPath == path && v.manifestSize == info.Size() && v.manifestMod.Equal(info.ModTime()) {
		m := v.manifest
		v.mu.Unlock()
		return m, nil
	}
	v.mu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("vite: read manifest %q: %w", path, err)
	}
	var m map[string]manifestEntry
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("vite: parse manifest %q: %w", path, err)
	}
	if m == nil {
		return nil, errors.New("vite: manifest is null")
	}
	v.mu.Lock()
	v.manifestPath = path
	v.manifestSize = info.Size()
	v.manifestMod = info.ModTime()
	v.manifest = m
	v.mu.Unlock()
	return m, nil
}

func (v *Vite) assetURL(file string) string {
	build := filepath.ToSlash(filepath.Clean(v.buildDir))
	build = strings.TrimPrefix(build, "./")
	build = strings.Trim(build, "/")
	if build == "." {
		build = ""
	}
	file = strings.TrimLeft(filepath.ToSlash(file), "/")
	if build == "" {
		return "/" + file
	}
	return "/" + build + "/" + file
}

func isCSSFile(file string) bool {
	return strings.HasSuffix(strings.ToLower(file), ".css")
}
