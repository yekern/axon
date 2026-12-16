package axon

import "github.com/spf13/cobra"

// CommandProvider registers a business command onto the root command, sharing
// the same app/logger/config as the built-in commands (core §6).
type CommandProvider interface {
	Register(root *cobra.Command, app *Application) error
}
