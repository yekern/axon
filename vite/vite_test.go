package vite_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/vite"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHot(t *testing.T) {
	public := t.TempDir()
	v := vite.New(config.ViteConfig{Enabled: true, PublicDir: public, BuildDir: "build", HotFile: "hot"})
	if v.IsHot() {
		t.Fatal("IsHot should be false without hot file")
	}
	writeFile(t, filepath.Join(public, "hot"), "http://localhost:5173/\n")
	if !v.IsHot() {
		t.Fatal("IsHot should be true with hot file")
	}
	got := string(v.Tags("resources/js/app.js", "resources/css/app.css", "resources/js/app.js", "/resources/js/app.js", "/resources/css/app.css"))
	want := `<script type="module" src="http://localhost:5173/@vite/client"></script>
<script type="module" src="http://localhost:5173/resources/js/app.js"></script>
<link rel="stylesheet" href="http://localhost:5173/resources/css/app.css">`
	if got != want {
		t.Fatalf("hot tags =\n%s\nwant\n%s", got, want)
	}

	// Defaults: hot_file=hot and trailing-slash-free URL handling.
	def := vite.New(config.ViteConfig{PublicDir: public})
	if !def.IsHot() {
		t.Fatal("default hot file should be detected")
	}
	writeFile(t, filepath.Join(public, "hot"), "http://localhost:5174")
	if got := string(def.Tags("main.js")); !strings.Contains(got, "http://localhost:5174/@vite/client") {
		t.Fatalf("default hot tags = %q", got)
	}

	if err := os.Remove(filepath.Join(public, "hot")); err != nil {
		t.Fatal(err)
	}
	if v.IsHot() {
		t.Fatal("IsHot should become false after removing hot file")
	}

	// Empty hot file still counts as hot and falls back to the default dev URL.
	writeFile(t, filepath.Join(public, "hot"), "   \n")
	if !v.IsHot() {
		t.Fatal("existing hot file should be hot")
	}
	if got := string(v.Tags("a.js")); !strings.Contains(got, "http://localhost:5173/@vite/client") {
		t.Fatalf("empty hot file tags = %q", got)
	}
}

func TestManifest(t *testing.T) {
	public := t.TempDir()
	manifest := `{
  "resources/js/app.js": {
    "file": "assets/app-abc.js",
    "isEntry": true,
    "css": ["assets/app-abc.css"],
    "imports": ["_shared-def.js"]
  },
  "_shared-def.js": {
    "file": "assets/shared-def.js",
    "css": ["assets/shared-def.css"],
    "imports": ["_vendor-ghi.js"]
  },
  "_vendor-ghi.js": {
    "file": "assets/vendor-ghi.js"
  },
  "resources/css/theme.css": {
    "file": "assets/theme-jkl.css",
    "isEntry": true
  },
  "cycle/a.js": {
    "file": "assets/a.js",
    "imports": ["cycle/b.js"]
  },
  "cycle/b.js": {
    "file": "assets/b.js",
    "imports": ["cycle/a.js"]
  }
}`
	// .vite/manifest.json takes precedence over legacy manifest.json.
	writeFile(t, filepath.Join(public, "build", ".vite", "manifest.json"), manifest)
	writeFile(t, filepath.Join(public, "build", "manifest.json"), `{"resources/js/app.js":{"file":"assets/legacy.js"}}`)

	v := vite.New(config.ViteConfig{Enabled: true, PublicDir: public, BuildDir: "build"})
	got := string(v.Tags("resources/js/app.js"))
	want := `<link rel="stylesheet" href="/build/assets/app-abc.css">
<link rel="stylesheet" href="/build/assets/shared-def.css">
<link rel="modulepreload" href="/build/assets/shared-def.js">
<link rel="modulepreload" href="/build/assets/vendor-ghi.js">
<script type="module" src="/build/assets/app-abc.js"></script>`
	if got != want {
		t.Fatalf("app tags =\n%s\nwant\n%s", got, want)
	}

	// Cycle terminates and does not preload the entry itself.
	cycle := string(v.Tags("cycle/a.js"))
	if !strings.Contains(cycle, `<link rel="modulepreload" href="/build/assets/b.js">`) ||
		!strings.Contains(cycle, `<script type="module" src="/build/assets/a.js"></script>`) {
		t.Fatalf("cycle tags = %q", cycle)
	}
	if strings.Contains(cycle, `href="/build/assets/a.js"`) {
		t.Fatalf("entry should not be modulepreloaded in cycle: %q", cycle)
	}

	// Legacy manifest.json fallback (without .vite dir).
	public2 := t.TempDir()
	writeFile(t, filepath.Join(public2, "build", "manifest.json"), `{"main.js":{"file":"assets/main-123.js"}}`)
	v2 := vite.New(config.ViteConfig{PublicDir: public2})
	if got := string(v2.Tags("main.js")); got != `<script type="module" src="/build/assets/main-123.js"></script>` {
		t.Fatalf("legacy manifest tags = %q", got)
	}
	// buildDir normalization (./dist -> /dist/...).
	public3 := t.TempDir()
	writeFile(t, filepath.Join(public3, "dist", ".vite", "manifest.json"), `{"main.js":{"file":"assets/main-123.js"}}`)
	v3norm := vite.New(config.ViteConfig{PublicDir: public3, BuildDir: "./dist"})
	if got := string(v3norm.Tags("main.js")); got != `<script type="module" src="/dist/assets/main-123.js"></script>` {
		t.Fatalf("normalized buildDir tags = %q", got)
	}

	// Missing / malformed / unknown-entry manifests log and return empty HTML.
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "build", ".vite", "manifest.json"), `{not json`)
	v3 := vite.New(config.ViteConfig{PublicDir: bad})
	if got := v3.Tags("app.js"); got != "" {
		t.Fatalf("malformed manifest tags = %q, want empty", got)
	}
	if got := v.Tags("does/not/exist.js"); got != "" {
		t.Fatalf("unknown entry tags = %q, want empty", got)
	}
	// Missing import also fails soft (logged + empty HTML).
	miss := t.TempDir()
	writeFile(t, filepath.Join(miss, "build", ".vite", "manifest.json"), `{"a.js":{"file":"assets/a.js","imports":["_missing.js"]}}`)
	if got := vite.New(config.ViteConfig{PublicDir: miss}).Tags("a.js"); got != "" {
		t.Fatalf("missing import tags = %q, want empty", got)
	}
	missing := vite.New(config.ViteConfig{PublicDir: t.TempDir()})
	if got := missing.Tags("app.js"); got != "" {
		t.Fatalf("missing manifest tags = %q, want empty", got)
	}
}

func TestTags(t *testing.T) {
	public := t.TempDir()
	manifest := `{
  "resources/js/app.js": {
    "file": "assets/app-123.js",
    "isEntry": true,
    "css": ["assets/app-123.css"],
    "imports": ["_vendor-456.js"]
  },
  "_vendor-456.js": {"file": "assets/vendor-456.js"},
  "resources/js/admin.js": {
    "file": "assets/admin-789.js",
    "isEntry": true,
    "imports": ["_vendor-456.js"]
  },
  "resources/css/app.css": {"file": "assets/app-999.css", "isEntry": true}
}`
	writeFile(t, filepath.Join(public, "build", ".vite", "manifest.json"), manifest)
	v := vite.New(config.ViteConfig{PublicDir: public})

	if got := string(v.Tags("resources/js/app.js")); got != `<link rel="stylesheet" href="/build/assets/app-123.css">
<link rel="modulepreload" href="/build/assets/vendor-456.js">
<script type="module" src="/build/assets/app-123.js"></script>` {
		t.Fatalf("simple prod tags = %q", got)
	}

	// CSS entry emits only a stylesheet link.
	if got := string(v.Tags("resources/css/app.css")); got != `<link rel="stylesheet" href="/build/assets/app-999.css">` {
		t.Fatalf("css entry tags = %q", got)
	}

	// Multiple entries: shared import preloaded once, scripts in entry order.
	multi := string(v.Tags("resources/js/app.js", "resources/js/admin.js"))
	if strings.Count(multi, `rel="modulepreload" href="/build/assets/vendor-456.js"`) != 1 {
		t.Fatalf("shared import preload duplicated: %q", multi)
	}
	appIdx := strings.Index(multi, `src="/build/assets/app-123.js"`)
	adminIdx := strings.Index(multi, `src="/build/assets/admin-789.js"`)
	if appIdx < 0 || adminIdx < 0 || appIdx > adminIdx {
		t.Fatalf("script order wrong: %q", multi)
	}

	// Empty entries.
	if got := v.Tags(); got != "" {
		t.Fatalf("empty prod entries = %q", got)
	}
	// Leading-slash variant of the same entry dedupes to one script.
	dup := string(v.Tags("resources/js/app.js", "/resources/js/app.js"))
	if strings.Count(dup, `src="/build/assets/app-123.js"`) != 1 {
		t.Fatalf("slash-variant entry duplicated: %q", dup)
	}
	// Manifest cache refreshes when the file size/content changes.
	cacheDir := t.TempDir()
	mpath := filepath.Join(cacheDir, "build", ".vite", "manifest.json")
	writeFile(t, mpath, `{"a.js":{"file":"assets/a-111.js"}}`)
	vc := vite.New(config.ViteConfig{PublicDir: cacheDir})
	if got := string(vc.Tags("a.js")); !strings.Contains(got, "assets/a-111.js") {
		t.Fatalf("initial cached manifest = %q", got)
	}
	writeFile(t, mpath, `{"a.js":{"file":"assets/a-22222.js"}}`)
	if got := string(vc.Tags("a.js")); !strings.Contains(got, "assets/a-22222.js") {
		t.Fatalf("refreshed manifest = %q", got)
	}

	// Hot file switches Tags to dev-server output even though manifest exists.
	writeFile(t, filepath.Join(public, "hot"), "http://localhost:5173")
	hot := string(v.Tags("resources/js/app.js"))
	if !strings.Contains(hot, `src="http://localhost:5173/@vite/client"`) ||
		!strings.Contains(hot, `src="http://localhost:5173/resources/js/app.js"`) {
		t.Fatalf("hot tags = %q", hot)
	}
	if strings.Contains(hot, "app-123") {
		t.Fatalf("hot tags used manifest hash: %q", hot)
	}
	if got := string(v.Tags()); !strings.Contains(got, "@vite/client") || strings.Count(got, "<script") != 1 {
		t.Fatalf("empty entries hot tags = %q", got)
	}

	// HTML attribute escaping for manifest URLs.
	esc := t.TempDir()
	writeFile(t, filepath.Join(esc, "build", ".vite", "manifest.json"), `{"e.js":{"file":"assets/a&b\"c.js"}}`)
	ve := vite.New(config.ViteConfig{PublicDir: esc})
	if got := string(ve.Tags("e.js")); !strings.Contains(got, `/build/assets/a&amp;b&#34;c.js`) {
		t.Fatalf("escaped tags = %q", got)
	}
}
