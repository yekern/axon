package axoncli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

func newAgentInitCmd() *cobra.Command {
	var force, withSkill bool
	var skillDir string
	cmd := &cobra.Command{
		Use:   "agent:init",
		Short: "generate AGENTS.md (and optional SKILL.md) for this Axon project",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("skill-dir") && !withSkill {
				return fmt.Errorf("--skill-dir requires --skill")
			}
			written, err := scaffold.GenerateAgentGuide(".", scaffold.AgentGuideOptions{
				Force:    force,
				Skill:    withSkill,
				SkillDir: skillDir,
			})
			if err != nil {
				return err
			}
			for _, p := range written {
				fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", p)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing AGENTS.md/SKILL.md")
	cmd.Flags().BoolVar(&withSkill, "skill", false, "also generate an Agent Skill file (SKILL.md)")
	cmd.Flags().StringVar(&skillDir, "skill-dir", scaffold.DefaultSkillDir, "output directory for SKILL.md (requires --skill)")
	return cmd
}
