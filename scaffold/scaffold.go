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
	"encoding/json"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"text/template"
	"time"
)

//go:embed templates
var templatesFS embed.FS

//go:embed templates_minimal
var templatesMinimalFS embed.FS

// modulePath is the framework's Go module path; generated go.mod files depend on it.
const modulePath = "github.com/yekern/axon"

// devFrameworkVersion is the placeholder version written when a development
// build has to point at the local framework checkout through a replace
// directive. It is intentionally never fetched from a module proxy.
const devFrameworkVersion = "v0.0.0"

// FrameworkVersion optionally pins the framework version written to generated
// go.mod files. Release builds may inject it with:
//
//	go build -ldflags "-X github.com/yekern/axon/scaffold.FrameworkVersion=v1.2.3" -o axon ./cmd
//
// When empty (the default), Generate resolves a release version from build
// metadata; local source builds fall back to an automatic replace directive that
// points generated projects at the local framework checkout.
var FrameworkVersion = ""

// pseudoVersionRe matches Go's VCS-derived pseudo-versions, e.g.
// v0.0.0-20261217081909-fc6086a7101c or v0.1.1-0.20261217081909-fc6086a7101c.
// Such versions are not guaranteed to exist on a module proxy.
var pseudoVersionRe = regexp.MustCompile(`[.-](?:0\.)?\d{14}-[0-9a-fA-F]{12}`)

// templateData is the substitution context for every template file.
type templateData struct {
	Module           string
	AppName          string
	FrameworkVersion string
	FrameworkReplace string // local checkout path for development builds; empty for releases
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

// Templates lists the available skeleton templates.
func Templates() []string { return []string{"default", "minimal"} }

// MetadataFile is written at the generated project root for future upgrade
// tooling. It records the framework and template versions without adding any
// upgrade command in this version.
const MetadataFile = ".axon.json"

// TemplateName and TemplateVersion identify the embedded skeleton generation.
const (
	TemplateName           = "default"
	TemplateVersion        = "1"
	MinimalTemplateName    = "minimal"
	MinimalTemplateVersion = "1"
)

// ProjectMetadata is persisted in MetadataFile. SchemaVersion is bumped only
// for incompatible metadata layout changes.
type ProjectMetadata struct {
	SchemaVersion    int    `json:"schema_version"`
	FrameworkVersion string `json:"framework_version"`
	Template         string `json:"template"`
	TemplateVersion  string `json:"template_version"`
	Module           string `json:"module"`
	AppName          string `json:"app_name,omitempty"`
}

// ReadMetadata loads and decodes the generated project's MetadataFile.
func ReadMetadata(dir string) (*ProjectMetadata, error) {
	b, err := os.ReadFile(filepath.Join(dir, MetadataFile))
	if err != nil {
		return nil, err
	}
	var meta ProjectMetadata
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, fmt.Errorf("scaffold: decode %s: %w", MetadataFile, err)
	}
	return &meta, nil
}

type generateHooks struct {
	render        func(src, dst string, data any) error
	writeMetadata func(dir string, meta ProjectMetadata) error
}

func writeProjectMetadata(dir string, meta ProjectMetadata) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return atomicWrite(filepath.Join(dir, MetadataFile), b, 0o644)
}

// Generate writes the full-featured project skeleton rooted at dir for the
// given module path.
func Generate(dir, module, appName string) error {
	return generateWithHooks(dir, module, appName, generateHooks{
		render:        render,
		writeMetadata: writeProjectMetadata,
	})
}

// GenerateMinimal writes the lightweight minimal API skeleton rooted at dir
// (config + logger + gin via the minimal package; no Redis/JWT/i18n/cloud SDK).
func GenerateMinimal(dir, module, appName string) error {
	return generateWithTemplate(MinimalTemplateName, dir, module, appName, generateHooks{
		writeMetadata: writeProjectMetadata,
	})
}

func generateWithHooks(dir, module, appName string, hooks generateHooks) error {
	return generateWithTemplate(TemplateName, dir, module, appName, hooks)
}

func generateWithTemplate(templateName, dir, module, appName string, hooks generateHooks) error {
	if module == "" {
		return fmt.Errorf("scaffold: module path is empty")
	}
	if appName == "" {
		appName = DirName(module)
	}
	templateFS := templatesFS
	templateRoot := "templates"
	templateVersion := TemplateVersion
	dirs := emptyDirs
	switch templateName {
	case TemplateName, "":
		templateName = TemplateName
	case MinimalTemplateName:
		templateFS = templatesMinimalFS
		templateRoot = "templates_minimal"
		templateVersion = MinimalTemplateVersion
		dirs = nil
	default:
		return fmt.Errorf("scaffold: unknown template %q", templateName)
	}
	if hooks.render == nil {
		hooks.render = func(src, dst string, data any) error {
			return renderFS(templateFS, src, dst, data)
		}
	}
	if hooks.writeMetadata == nil {
		hooks.writeMetadata = writeProjectMetadata
	}
	frameworkVersion, frameworkReplace, err := resolveFramework()
	if err != nil {
		return err
	}
	appKey, err := generateAppKey()
	if err != nil {
		return fmt.Errorf("scaffold: app key: %w", err)
	}
	data := templateData{
		Module:           module,
		AppName:          appName,
		FrameworkVersion: frameworkVersion,
		FrameworkReplace: goModPath(frameworkReplace),
		JWTSecret:        generateSecret(),
		AppKey:           appKey,
	}

	dir = filepath.Clean(dir)
	// Never overwrite an existing project: re-running new would clobber user
	// edits and rotate the keys in .env. An existing empty directory is allowed
	// and replaced only after the complete tree has rendered successfully.
	var targetExists bool
	if entries, rerr := os.ReadDir(dir); rerr == nil {
		if len(entries) > 0 {
			return fmt.Errorf("scaffold: target directory %q is not empty (refusing to overwrite)", dir)
		}
		targetExists = true
	} else if !os.IsNotExist(rerr) {
		return rerr
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// Render into a sibling temp directory so the final rename is atomic on
	// the same filesystem and any failure leaves the target untouched/absent.
	tmpDir, err := os.MkdirTemp(parent, ".axon-scaffold-*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	if err := os.Chmod(tmpDir, 0o755); err != nil {
		return err
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(tmpDir, filepath.FromSlash(d)), 0o755); err != nil {
			return err
		}
	}
	if err := fs.WalkDir(templateFS, templateRoot, func(p string, d fs.DirEntry, err error) error {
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
		return hooks.render(p, filepath.Join(tmpDir, filepath.FromSlash(outRel)), data)
	}); err != nil {
		return err
	}
	meta := ProjectMetadata{
		SchemaVersion:    1,
		FrameworkVersion: frameworkVersion,
		Template:         templateName,
		TemplateVersion:  templateVersion,
		Module:           module,
		AppName:          appName,
	}
	if err := hooks.writeMetadata(tmpDir, meta); err != nil {
		return fmt.Errorf("scaffold: metadata: %w", err)
	}

	if targetExists {
		// Remove only an empty target; os.Remove fails if the directory became
		// non-empty concurrently, preserving the non-overwrite guarantee.
		if err := os.Remove(dir); err != nil {
			return fmt.Errorf("scaffold: target directory %q changed during generation: %w", dir, err)
		}
	}
	if err := os.Rename(tmpDir, dir); err != nil {
		return fmt.Errorf("scaffold: commit %q: %w", dir, err)
	}
	committed = true
	return nil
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

// resolveFramework determines the framework version written to generated
// go.mod files and, for local development builds, the checkout path to use in
// a replace directive.
func resolveFramework() (version, replace string, err error) {
	if v := strings.TrimSpace(FrameworkVersion); v != "" {
		return v, "", nil
	}
	if v, ok := releaseVersionFromBuild(); ok {
		return v, "", nil
	}
	if root, ok := localModuleRoot(); ok {
		return devFrameworkVersion, root, nil
	}
	return "", "", fmt.Errorf("scaffold: framework version is unknown; build with -ldflags '-X %s/scaffold.FrameworkVersion=vX.Y.Z' or run from the framework source tree", modulePath)
}

// releaseVersionFromBuild returns a published release version recorded in the
// binary's build info. Local VCS builds carry pseudo-versions and are therefore
// treated as development builds.
func releaseVersionFromBuild() (string, bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	if info.Main.Path != modulePath && !strings.HasPrefix(info.Main.Path, modulePath+"/") {
		return "", false
	}
	v := strings.TrimSpace(info.Main.Version)
	if v == "" || v == "(devel)" || v == devFrameworkVersion || !strings.HasPrefix(v, "v") || pseudoVersionRe.MatchString(v) {
		return "", false
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.modified" && s.Value == "true" {
			return "", false
		}
	}
	return v, true
}

// localModuleRoot locates the framework checkout containing this source file,
// falling back to an ancestor lookup from the current directory for -trimpath
// development test binaries.
func localModuleRoot() (string, bool) {
	if _, file, _, ok := runtime.Caller(0); ok {
		if root, ok := findModuleRoot(filepath.Dir(file)); ok {
			return root, true
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if root, ok := findModuleRoot(wd); ok {
			return root, true
		}
	}
	return "", false
}

func findModuleRoot(start string) (string, bool) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", false
	}
	for {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.TrimSpace(line) == "module "+modulePath {
					return dir, true
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func goModPath(dir string) string {
	if dir == "" {
		return ""
	}
	p := filepath.ToSlash(dir)
	if strings.ContainsAny(p, " \t\r\n\"'`") {
		return strconv.Quote(p)
	}
	return p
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
