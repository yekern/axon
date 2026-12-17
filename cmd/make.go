package main

import (
	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

func newMakeCmd() *cobra.Command {
	make := &cobra.Command{
		Use:   "make",
		Short: "generate a file in the current project (model/handler/service/provider/command/migration/middleware/factory/seeder)",
	}

	var fields string
	model := &cobra.Command{
		Use:   "model <Name>",
		Short: "generate internal/models/<name>.go",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return scaffold.Make(".", "model", args[0], fields)
		},
	}
	model.Flags().StringVar(&fields, "fields", "", `model fields in "name:type name:type" form`)
	make.AddCommand(model)

	for _, kind := range scaffold.Kinds() {
		if kind == "model" {
			continue // handled above (has --fields)
		}
		k := kind
		make.AddCommand(&cobra.Command{
			Use:   k + " <Name>",
			Short: "generate a " + k + " file",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return scaffold.Make(".", k, args[0], "")
			},
		})
	}
	return make
}
