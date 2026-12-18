package axoncli

import (
	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

func newMakeCmd() *cobra.Command {
	make := &cobra.Command{
		Use:   "make",
		Short: "generate a file in the current project (model/repository/handler/test/service/request/provider/command/middleware/event/listener/job/notification/policy/task/migration/factory/seeder)",
	}

	fieldKinds := []struct {
		kind  string
		short string
	}{
		{"model", "generate internal/models/<name>.go"},
		{"request", "generate internal/requests/<name>.go"},
		{"event", "generate internal/events/<name>.go"},
	}
	hasFields := map[string]bool{}
	for _, fk := range fieldKinds {
		kind := fk.kind
		hasFields[kind] = true
		var fields string
		cmd := &cobra.Command{
			Use:   kind + " <Name>",
			Short: fk.short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return scaffold.Make(".", kind, args[0], fields)
			},
		}
		cmd.Flags().StringVar(&fields, "fields", "", `fields in "name:type name:type" form`)
		make.AddCommand(cmd)
	}

	for _, kind := range scaffold.Kinds() {
		if hasFields[kind] {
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
