package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newVersionCmd(name, version string) *cobra.Command {
	if name == "" {
		name = "axon"
	}
	if version == "" {
		version = "dev"
	}
	return &cobra.Command{
		Use:   "version",
		Short: "print the " + name + " version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "%s version %s\n", name, version)
			return nil
		},
	}
}
