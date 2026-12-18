package axoncli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

func newNewCmd() *cobra.Command {
	var minimalTemplate bool
	cmd := &cobra.Command{
		Use:   "new <module-path>",
		Short: "generate a project skeleton from embedded templates",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				fmt.Println("available templates:", strings.Join(scaffold.Templates(), ", "))
				return nil
			}
			module := args[0]
			dir := scaffold.DirName(module)
			templateName := "default"
			if minimalTemplate {
				templateName = "minimal"
			}
			fmt.Printf("generating %s (%s) into %s/\n", module, templateName, dir)
			var err error
			if minimalTemplate {
				err = scaffold.GenerateMinimal(dir, module, "")
			} else {
				err = scaffold.Generate(dir, module, "")
			}
			if err != nil {
				return err
			}
			if minimalTemplate {
				fmt.Printf("done. next: cd %s && go mod tidy && go run .\n", dir)
			} else {
				fmt.Printf("done. next: cd %s && go mod tidy && go run . serve\n", dir)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&minimalTemplate, "minimal", false, "generate the minimal API skeleton (no Redis/JWT/i18n/cloud SDK)")
	return cmd
}
