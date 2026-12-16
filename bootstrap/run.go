package bootstrap

import (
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
// --config). key:generate and business commands that never call boot() stay
// standalone. The app is booted at most once (sync.Once).
func NewRootCommand(name, version string, providers []container.Provider, cmds []axon.CommandProvider) (*cobra.Command, error) {
	root := &cobra.Command{
		Use:           name,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	var configPath string
	root.PersistentFlags().StringVar(&configPath, "config", "", "config file path (default ./config.toml)")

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
		newMigrateRollbackCmd(boot),
		newRoutesCmd(boot),
		newKeygenCmd(),
	)

	// Business commands register against the lazy boot closure (no eager boot).
	for _, cp := range cmds {
		if err := cp.Register(root, boot); err != nil {
			return nil, err
		}
	}
	return root, nil
}
