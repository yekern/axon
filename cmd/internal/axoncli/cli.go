// Package axoncli builds the framework CLI. It is shared by cmd (local
// compatibility entrypoint) and cmd/axon (go install entrypoint).
package axoncli

import (
	"github.com/spf13/cobra"

	"github.com/yekern/axon/bootstrap"
)

// Version is the CLI version. It can be overridden with -ldflags.
var Version = "0.2.0"

// NewRootCommand builds the framework CLI root command.
func NewRootCommand() (*cobra.Command, error) {
	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: Version})
	if err != nil {
		return nil, err
	}
	root.AddCommand(newNewCmd(), newMakeCmd(), newAgentInitCmd())
	return root, nil
}

// Run executes the framework CLI.
func Run() error {
	root, err := NewRootCommand()
	if err != nil {
		return err
	}
	return root.Execute()
}
