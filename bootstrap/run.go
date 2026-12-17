package bootstrap

import (
	"sync"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
)

// Run builds the command tree (built-in serve/migrate/routes:list/key:generate
// plus injected business commands) and executes it. This is the entrypoint a
// generated project's main.go calls (core-architecture §3 step 8).
func Run(opts Options) error {
	root, err := NewRootCommand(opts)
	if err != nil {
		return err
	}
	return root.Execute()
}

// NewRootCommand builds the root command with a lazy-booted app: commands that
// need the composition root call boot() inside their RunE (after cobra parses
// --config). key:generate and business commands that never call boot() stay
// standalone. The app is booted at most once (sync.Once).
func NewRootCommand(opts Options) (*cobra.Command, error) {
	root := &cobra.Command{
		Use:           opts.Name,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	// Seed the flag from Options.ConfigPath so the documented default is
	// preserved when --config is omitted; the flag still wins when supplied.
	configPath := opts.ConfigPath
	root.PersistentFlags().StringVar(&configPath, "config", configPath, "config file path (default ./config.toml)")

	var once sync.Once
	var app *axon.Application
	var bootErr error
	boot := func() (*axon.Application, error) {
		once.Do(func() {
			bootOpts := opts
			bootOpts.ConfigPath = configPath
			app, bootErr = Bootstrap(bootOpts)
		})
		return app, bootErr
	}

	root.AddCommand(
		newServeCmd(boot),
		newMigrateCmd(boot),
		newMigrateRollbackCmd(boot),
		newMigrateStatusCmd(boot),
		newMigrateFreshCmd(boot),
		newRoutesCmd(boot),
		newKeygenCmd(),
		newSeedCmd(boot),
	)

	// Business commands register against the lazy boot closure (no eager boot).
	for _, cp := range opts.Commands {
		if err := cp.Register(root, boot); err != nil {
			return nil, err
		}
	}
	return root, nil
}
