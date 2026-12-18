// Package axoncli builds the framework CLI. It is shared by cmd (local
// compatibility entrypoint) and cmd/axon (go install entrypoint).
package axoncli

import (
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon/bootstrap"
)

// Version is the CLI version. It can be overridden with -ldflags. When empty,
// the version is resolved from the module build info (so go install @vX.Y.Z
// reports the installed tag); builds without a resolved module version report "dev".
var Version = ""

func resolveVersion() string {
	if v := strings.TrimSpace(Version); v != "" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

// NewRootCommand builds the framework CLI root command.
func NewRootCommand() (*cobra.Command, error) {
	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: resolveVersion()})
	if err != nil {
		return nil, err
	}
	root.AddCommand(newNewCmd(), newMakeCmd(), newBuildCmd(), newAgentInitCmd())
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
