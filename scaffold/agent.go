package scaffold

import (
	"embed"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed agent_assets
var agentAssetsFS embed.FS

// DefaultSkillDir is where `axon agent:init --skill` writes SKILL.md relative
// to the project root unless --skill-dir overrides it.
const DefaultSkillDir = ".claude/skills/axon"

// AgentGuideOptions controls GenerateAgentGuide.
type AgentGuideOptions struct {
	Force    bool
	Skill    bool
	SkillDir string
}

// agentData is the substitution context for AGENTS.md and SKILL.md templates.
type agentData struct {
	Module           string
	AppName          string
	FrameworkVersion string
	FrameworkReplace string
}

// GenerateAgentGuide writes AGENTS.md (and optionally SKILL.md) for an Axon
// project or the framework repository itself. Existing targets are refused
// unless Force is set; all targets are checked and rendered before writing.
func GenerateAgentGuide(dir string, opts AgentGuideOptions) ([]string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	dir = filepath.Clean(dir)

	mode, data, err := resolveAgentTarget(dir)
	if err != nil {
		return nil, err
	}

	rawSkillDir := opts.SkillDir
	skillDir := strings.TrimSpace(rawSkillDir)
	if opts.Skill && rawSkillDir != "" && skillDir == "" {
		return nil, fmt.Errorf("scaffold: skill directory is empty")
	}

	type output struct {
		src string
		dst string
	}
	outputs := []output{{
		src: path.Join("agent_assets", mode, "AGENTS.md.tmpl"),
		dst: filepath.Join(dir, "AGENTS.md"),
	}}
	if opts.Skill {
		if skillDir == "" {
			skillDir = DefaultSkillDir
		}
		targetDir := skillDir
		if !filepath.IsAbs(targetDir) {
			targetDir = filepath.Join(dir, targetDir)
		}
		outputs = append(outputs, output{
			src: path.Join("agent_assets", mode, "SKILL.md.tmpl"),
			dst: filepath.Join(targetDir, "SKILL.md"),
		})
	}

	for _, out := range outputs {
		info, err := os.Stat(out.dst)
		if err == nil {
			if info.IsDir() {
				return nil, fmt.Errorf("scaffold: %s is a directory", out.dst)
			}
			if !opts.Force {
				return nil, fmt.Errorf("scaffold: %s already exists (use --force to overwrite)", out.dst)
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}

	contents := make([][]byte, len(outputs))
	for i, out := range outputs {
		b, err := renderBytesFS(agentAssetsFS, out.src, out.dst, data)
		if err != nil {
			return nil, fmt.Errorf("scaffold: render agent guide: %w", err)
		}
		contents[i] = b
	}
	for _, out := range outputs {
		if err := os.MkdirAll(filepath.Dir(out.dst), 0o755); err != nil {
			return nil, err
		}
	}
	written := make([]string, 0, len(outputs))
	for i, out := range outputs {
		if err := atomicWrite(out.dst, contents[i], 0o644); err != nil {
			return nil, err
		}
		written = append(written, displayAgentPath(dir, out.dst))
	}
	return written, nil
}

func resolveAgentTarget(dir string) (mode string, data agentData, err error) {
	meta, merr := ReadMetadata(dir)
	if merr == nil {
		templateName := strings.TrimSpace(meta.Template)
		if templateName == "" {
			templateName = TemplateName
		}
		if templateName != TemplateName && templateName != MinimalTemplateName {
			return "", agentData{}, fmt.Errorf("scaffold: %s declares unknown template %q", MetadataFile, templateName)
		}
		module := strings.TrimSpace(meta.Module)
		if module == "" {
			module, err = readGoModulePath(dir)
			if err != nil {
				return "", agentData{}, err
			}
		}
		appName := strings.TrimSpace(meta.AppName)
		if appName == "" {
			appName = DirName(module)
		}
		version := strings.TrimSpace(meta.FrameworkVersion)
		if version == "" {
			version = frameworkVersionForExisting(dir)
		}
		return templateName, agentData{
			Module:           module,
			AppName:          appName,
			FrameworkVersion: version,
		}, nil
	}
	if !os.IsNotExist(merr) {
		return "", agentData{}, fmt.Errorf("scaffold: read %s: %w", MetadataFile, merr)
	}

	module, moduleErr := readGoModulePath(dir)
	if moduleErr == nil && module == modulePath {
		return "framework", agentData{Module: module, AppName: "Axon Framework"}, nil
	}
	if detected, derr := DetectProject(dir); derr == nil {
		return TemplateName, agentData{
			Module:           detected,
			AppName:          DirName(detected),
			FrameworkVersion: frameworkVersionForExisting(dir),
		}, nil
	}
	return "", agentData{}, fmt.Errorf("scaffold: not an Axon project (no %s and go.mod is not %s)", MetadataFile, modulePath)
}

func renderAgentAssets(dir, templateName string, data templateData) error {
	src := path.Join("agent_assets", templateName, "AGENTS.md.tmpl")
	dst := filepath.Join(dir, "AGENTS.md")
	out, err := renderBytesFS(agentAssetsFS, src, dst, agentData{
		Module:           data.Module,
		AppName:          data.AppName,
		FrameworkVersion: data.FrameworkVersion,
		FrameworkReplace: data.FrameworkReplace,
	})
	if err != nil {
		return fmt.Errorf("scaffold: render agent guide: %w", err)
	}
	return atomicWrite(dst, out, 0o644)
}

func readGoModulePath(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			if module := strings.TrimSpace(strings.TrimPrefix(line, "module ")); module != "" {
				return module, nil
			}
		}
	}
	return "", fmt.Errorf("scaffold: go.mod missing module directive")
}

func frameworkVersionForExisting(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(strings.TrimSpace(line))
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == modulePath && strings.HasPrefix(fields[i+1], "v") {
					return fields[i+1]
				}
			}
		}
	}
	if version, _, err := resolveFramework(); err == nil {
		return version
	}
	return ""
}

func displayAgentPath(dir, dst string) string {
	rel, err := filepath.Rel(dir, dst)
	if err == nil && rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return dst
}
