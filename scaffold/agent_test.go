package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readAgentFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestGenerateAgentGuideDefaultAndMinimal(t *testing.T) {
	root := t.TempDir()

	dir := filepath.Join(root, "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	agents := readAgentFile(t, filepath.Join(dir, "AGENTS.md"))
	for _, want := range []string{
		"# AGENTS.md — demo", "example.com/demo", "模板 `default`",
		"app/routes/", "axon make model", "go run . migrate", "go test ./...",
	} {
		if !strings.Contains(agents, want) {
			t.Fatalf("default AGENTS.md missing %q:\n%s", want, agents)
		}
	}
	if strings.Contains(agents, "scripts/verify-release.sh") {
		t.Fatalf("default AGENTS.md unexpectedly contains framework-repo content:\n%s", agents)
	}

	mini := filepath.Join(root, "mini")
	if err := GenerateMinimal(mini, "example.com/mini", ""); err != nil {
		t.Fatalf("GenerateMinimal: %v", err)
	}
	miniAgents := readAgentFile(t, filepath.Join(mini, "AGENTS.md"))
	for _, want := range []string{
		"# AGENTS.md — mini", "example.com/mini", "模板 `minimal`",
		"minimal.Run", "Register", ":8080", "go test ./...",
	} {
		if !strings.Contains(miniAgents, want) {
			t.Fatalf("minimal AGENTS.md missing %q:\n%s", want, miniAgents)
		}
	}
	for _, forbidden := range []string{"axon make model", "app/routes/", "internal/models", "go run . migrate", "docs/manual/"} {
		if strings.Contains(miniAgents, forbidden) {
			t.Fatalf("minimal AGENTS.md unexpectedly contains %q:\n%s", forbidden, miniAgents)
		}
	}
}

func TestGenerateAgentGuideFrameworkRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/yekern/axon\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	written, err := GenerateAgentGuide(dir, AgentGuideOptions{Skill: true})
	if err != nil {
		t.Fatalf("GenerateAgentGuide: %v", err)
	}
	wantWritten := []string{"AGENTS.md", ".claude/skills/axon/SKILL.md"}
	if strings.Join(written, ",") != strings.Join(wantWritten, ",") {
		t.Fatalf("written = %v, want %v", written, wantWritten)
	}
	agents := readAgentFile(t, filepath.Join(dir, "AGENTS.md"))
	for _, want := range []string{"scripts/verify-release.sh", "docs/project/tasks.md", "cmd/axon", "docs/reviews/"} {
		if !strings.Contains(agents, want) {
			t.Fatalf("framework AGENTS.md missing %q:\n%s", want, agents)
		}
	}
	skill := readAgentFile(t, filepath.Join(dir, ".claude/skills/axon/SKILL.md"))
	for _, want := range []string{"---\nname: axon\ndescription:", "Axon Framework", "verify-release.sh"} {
		if !strings.Contains(skill, want) {
			t.Fatalf("framework SKILL.md missing %q:\n%s", want, skill)
		}
	}
}

func TestGenerateAgentGuideOverwriteAndPreflight(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	agentsPath := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte("custom agents"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateAgentGuide(dir, AgentGuideOptions{}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("GenerateAgentGuide without --force err = %v, want already exists", err)
	}
	if got := readAgentFile(t, agentsPath); got != "custom agents" {
		t.Fatalf("AGENTS.md changed after refused overwrite: %q", got)
	}
	if _, err := GenerateAgentGuide(dir, AgentGuideOptions{Force: true}); err != nil {
		t.Fatalf("GenerateAgentGuide --force: %v", err)
	}
	if got := readAgentFile(t, agentsPath); !strings.Contains(got, "example.com/demo") {
		t.Fatalf("AGENTS.md not regenerated:\n%s", got)
	}

	// A conflicting skill target must block before AGENTS.md is written.
	if err := os.Remove(agentsPath); err != nil {
		t.Fatal(err)
	}
	skillTarget := filepath.Join(dir, DefaultSkillDir, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillTarget, []byte("keep skill"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GenerateAgentGuide(dir, AgentGuideOptions{Skill: true}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("skill conflict err = %v, want already exists", err)
	}
	if _, err := os.Stat(agentsPath); !os.IsNotExist(err) {
		t.Fatalf("AGENTS.md should not be written when skill preflight fails: %v", err)
	}
	if got := readAgentFile(t, skillTarget); got != "keep skill" {
		t.Fatalf("existing SKILL.md changed after refused overwrite: %q", got)
	}

	written, err := GenerateAgentGuide(dir, AgentGuideOptions{Force: true, Skill: true, SkillDir: "custom/skills/axon"})
	if err != nil {
		t.Fatalf("GenerateAgentGuide custom skill dir: %v", err)
	}
	if strings.Join(written, ",") != "AGENTS.md,custom/skills/axon/SKILL.md" {
		t.Fatalf("written = %v", written)
	}
	skill := readAgentFile(t, filepath.Join(dir, "custom/skills/axon/SKILL.md"))
	for _, want := range []string{"---\nname: axon\ndescription:", "example.com/demo", "模板 `default`"} {
		if !strings.Contains(skill, want) {
			t.Fatalf("default SKILL.md missing %q:\n%s", want, skill)
		}
	}
	if _, err := GenerateAgentGuide(dir, AgentGuideOptions{Force: true, Skill: true, SkillDir: "   "}); err == nil || !strings.Contains(err.Error(), "skill directory is empty") {
		t.Fatalf("empty skill dir err = %v", err)
	}
}

func TestGenerateAgentGuideDetectionErrors(t *testing.T) {
	t.Run("non-Axon directory", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := GenerateAgentGuide(dir, AgentGuideOptions{}); err == nil || !strings.Contains(err.Error(), "not an Axon project") {
			t.Fatalf("err = %v, want not an Axon project", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); !os.IsNotExist(err) {
			t.Fatalf("AGENTS.md should not be written: %v", err)
		}
	})

	t.Run("corrupt metadata", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, MetadataFile), []byte("{bad"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateAgentGuide(dir, AgentGuideOptions{}); err == nil {
			t.Fatal("expected error for corrupt metadata")
		}
	})

	t.Run("unknown template", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, MetadataFile), []byte(`{"template":"weird","module":"example.com/x"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateAgentGuide(dir, AgentGuideOptions{}); err == nil || !strings.Contains(err.Error(), "unknown template") {
			t.Fatalf("err = %v, want unknown template", err)
		}
	})

	t.Run("legacy project without metadata", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "internal"), 0o755); err != nil {
			t.Fatal(err)
		}
		gomod := "module example.com/legacy\n\ngo 1.27.3\n\nrequire github.com/yekern/axon v0.2.0\n"
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := GenerateAgentGuide(dir, AgentGuideOptions{}); err != nil {
			t.Fatalf("legacy project GenerateAgentGuide: %v", err)
		}
		agents := readAgentFile(t, filepath.Join(dir, "AGENTS.md"))
		for _, want := range []string{"example.com/legacy", "模板 `default`", "v0.2.0"} {
			if !strings.Contains(agents, want) {
				t.Fatalf("legacy AGENTS.md missing %q:\n%s", want, agents)
			}
		}
	})
}
