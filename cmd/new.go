package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

func newNewCmd() *cobra.Command {
	return &cobra.Command{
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
			fmt.Printf("generating %s into %s/\n", module, dir)
			if err := scaffold.Generate(dir, module, ""); err != nil {
				return err
			}
			fmt.Printf("done. next: cd %s && go mod tidy && go run . serve\n", dir)
			return nil
		},
	}
}
