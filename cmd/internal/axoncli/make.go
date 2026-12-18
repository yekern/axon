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
		{"model", "generate internal/models/[<dir>/]<name>.go"},
		{"request", "generate internal/requests/[<dir>/]<name>.go"},
		{"event", "generate internal/events/[<dir>/]<name>.go"},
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

	shortShorts := map[string]string{
		"handler":    "generate internal/handlers/[<dir>/]<name>.go",
		"test":       "generate internal/handlers/[<dir>/]<name>_test.go",
		"service":    "generate internal/services/[<dir>/]<name>.go",
		"provider":   "generate app/providers/[<dir>/]<name>.go",
		"middleware": "generate app/middleware/[<dir>/]<name>.go",
	}
	for _, kind := range scaffold.Kinds() {
		if hasFields[kind] {
			continue // handled above (has --fields)
		}
		k := kind
		short := shortShorts[k]
		if short == "" {
			if k == "migration" {
				short = "generate database/migrations/<ts>_<name>.sql (flat; goose requires root)"
			} else {
				short = "generate a " + k + " file ([<dir>/]<Name> supported)"
			}
		}
		make.AddCommand(&cobra.Command{
			Use:   k + " <Name>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return scaffold.Make(".", k, args[0], "")
			},
		})
	}
	return make
}
