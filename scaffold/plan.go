package scaffold

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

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
	"database/migrations",
	"views",
}

type templatePlan struct {
	name    string
	fs      fs.FS
	root    string
	version string
	dirs    []string
	target  string
	data    templateData
}

func buildTemplatePlan(templateName, dir, module, appName string, hooks generateHooks) (*templatePlan, generateHooks, error) {
	if module == "" {
		return nil, hooks, fmt.Errorf("scaffold: module path is empty")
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
		return nil, hooks, fmt.Errorf("scaffold: unknown template %q", templateName)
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
		return nil, hooks, err
	}
	appKey, err := generateAppKey()
	if err != nil {
		return nil, hooks, fmt.Errorf("scaffold: app key: %w", err)
	}
	data := templateData{
		Module:           module,
		AppName:          appName,
		FrameworkVersion: frameworkVersion,
		FrameworkReplace: goModPath(frameworkReplace),
		JWTSecret:        generateSecret(),
		AppKey:           appKey,
	}
	return &templatePlan{
		name:    templateName,
		fs:      templateFS,
		root:    templateRoot,
		version: templateVersion,
		dirs:    dirs,
		target:  filepath.Clean(dir),
		data:    data,
	}, hooks, nil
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
