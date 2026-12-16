package bootstrap

import (
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/container"
)

// Run builds the command tree (built-in serve/migrate/routes:list/key:generate
// plus injected business commands) and executes it. This is the entrypoint a
// generated project's main.go calls (core-architecture §3 step 8).
func Run(name, version string, providers []container.Provider, cmds []axon.CommandProvider) error {
	root, err := NewRootCommand(name, version, providers, cmds)
	if err != nil {
		return err
	}
	return root.Execute()
}

// NewRootCommand builds the root command with a lazy-booted app: commands that
// need the composition root call boot() inside their RunE (after cobra parses
// --config). key:generate is standalone and never boots.
func NewRootCommand(name, version string, providers []container.Provider, cmds []axon.CommandProvider) (*cobra.Command, error) {
	root := &cobra.Command{
		Use:           name,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	// Seed the default from os.Args so eager registration of business commands
	// (below) uses the same value cobra later parses.
	configPath := configFromArgs(os.Args[1:])
	root.PersistentFlags().StringVar(&configPath, "config", configPath, "config file path (default ./config.toml)")

	var once sync.Once
	var app *axon.Application
	var bootErr error
	boot := func() (*axon.Application, error) {
		once.Do(func() {
			app, bootErr = Bootstrap(name, version, configPath, providers, cmds)
		})
		return app, bootErr
	}

	root.AddCommand(
		newServeCmd(boot),
		newMigrateCmd(boot),
		newRoutesCmd(boot),
		newKeygenCmd(),
	)

	// Business commands receive the concrete app at registration (core §6). Boot
	// it once now; the app is built eagerly only when business commands exist.
	if len(cmds) > 0 {
		a, err := boot()
		if err != nil {
			return nil, err
		}
		for _, cp := range cmds {
			if err := cp.Register(root, a); err != nil {
				return nil, err
			}
		}
	}
	return root, nil
}

// configFromArgs scans os.Args for --config / --config= (a persistent flag may
// appear before or after the subcommand name).
func configFromArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--config" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, "--config=") {
			return strings.TrimPrefix(a, "--config=")
		}
	}
	return ""
}
