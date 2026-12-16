package axon

import "github.com/spf13/cobra"

// CommandProvider registers a business command onto the root command. boot
// resolves the composition root lazily — config is loaded only once the command
// actually runs, so key:generate/help and other no-app commands never boot.
type CommandProvider interface {
	Register(root *cobra.Command, boot func() (*Application, error)) error
}
