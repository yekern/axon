package main

import (
	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
)

// newRootCmd builds the axon root command with the built-in subcommands.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "axon",
		Short:         "axon framework CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("config", "", "config file path (default ./config.toml)")
	root.AddCommand(newServeCmd(), newMigrateCmd(), newRoutesCmd(), newKeygenCmd())
	return root
}

// boot builds the composition root from the command's --config flag.
func boot(cmd *cobra.Command, cmds []axon.CommandProvider) (*axon.Application, error) {
	configPath, _ := cmd.Flags().GetString("config")
	return bootstrap.Bootstrap("axon", version, configPath, nil, cmds)
}
