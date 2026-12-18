// Package scaffold embeds the project-skeleton templates used by `axon new`
// (and `axon make`). Templates are text/template files under templates/ with a
// .tmpl suffix; a dot- prefix on the base name maps to a leading dot in the
// output (dot-env.example → .env.example).
package scaffold

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// DirName returns the directory name for a module path (its last segment).
func DirName(module string) string {
	parts := strings.Split(strings.TrimSuffix(module, "/"), "/")
	return parts[len(parts)-1]
}

// Templates lists the available skeleton templates.
func Templates() []string { return []string{"default", "minimal"} }

type generateHooks struct {
	render        func(src, dst string, data any) error
	writeMetadata func(dir string, meta ProjectMetadata) error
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
	plan, hooks, err := buildTemplatePlan(templateName, dir, module, appName, hooks)
	if err != nil {
		return err
	}
	targetExists, parent, err := prepareTarget(plan.target)
	if err != nil {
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
	for _, d := range plan.dirs {
		if err := os.MkdirAll(filepath.Join(tmpDir, filepath.FromSlash(d)), 0o755); err != nil {
			return err
		}
	}
	if err := renderTemplateTree(plan.fs, plan.root, tmpDir, plan.data, hooks.render); err != nil {
		return err
	}
	if err := renderAgentAssets(tmpDir, plan.name, plan.data); err != nil {
		return err
	}
	meta := ProjectMetadata{
		SchemaVersion:    1,
		FrameworkVersion: plan.data.FrameworkVersion,
		Template:         plan.name,
		TemplateVersion:  plan.version,
		Module:           plan.data.Module,
		AppName:          plan.data.AppName,
	}
	if err := hooks.writeMetadata(tmpDir, meta); err != nil {
		return fmt.Errorf("scaffold: metadata: %w", err)
	}
	if err := commitTarget(plan.target, tmpDir, targetExists); err != nil {
		return err
	}
	committed = true
	return nil
}

func prepareTarget(dir string) (exists bool, parent string, err error) {
	// Never overwrite an existing project: re-running new would clobber user
	// edits and rotate the keys in .env. An existing empty directory is allowed
	// and replaced only after the complete tree has rendered successfully.
	if entries, rerr := os.ReadDir(dir); rerr == nil {
		if len(entries) > 0 {
			return false, "", fmt.Errorf("scaffold: target directory %q is not empty (refusing to overwrite)", dir)
		}
		exists = true
	} else if !os.IsNotExist(rerr) {
		return false, "", rerr
	}
	parent = filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return false, "", err
	}
	return exists, parent, nil
}

func commitTarget(dir, tmpDir string, targetExists bool) error {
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
	return nil
}
