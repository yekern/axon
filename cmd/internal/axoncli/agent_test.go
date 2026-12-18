package axoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/scaffold"
)

func TestAgentInitCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := scaffold.Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	t.Chdir(dir)

	root, err := NewRootCommand()
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	found, _, err := root.Find([]string{"agent:init"})
	if err != nil || found.Name() != "agent:init" {
		t.Fatalf("agent:init not registered: cmd=%v err=%v", found, err)
	}

	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"agent:init", "--force", "--skill"})
	if err := root.Execute(); err != nil {
		t.Fatalf("agent:init --force --skill: %v\n%s", err, out.String())
	}
	for _, want := range []string{"wrote AGENTS.md", "wrote .claude/skills/axon/SKILL.md"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	for _, rel := range []string{"AGENTS.md", ".claude/skills/axon/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("missing generated %s: %v", rel, err)
		}
	}
	skill, err := os.ReadFile(filepath.Join(dir, ".claude/skills/axon/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(skill), "---\nname: axon\ndescription:") {
		t.Fatalf("SKILL.md missing frontmatter:\n%s", skill)
	}

	root2, err := NewRootCommand()
	if err != nil {
		t.Fatal(err)
	}
	root2.SetArgs([]string{"agent:init"})
	if err := root2.Execute(); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("agent:init without --force err = %v, want already exists", err)
	}

	root3, err := NewRootCommand()
	if err != nil {
		t.Fatal(err)
	}
	root3.SetArgs([]string{"agent:init", "--force", "--skill-dir", "custom"})
	if err := root3.Execute(); err == nil || !strings.Contains(err.Error(), "--skill-dir requires --skill") {
		t.Fatalf("--skill-dir without --skill err = %v", err)
	}
}
