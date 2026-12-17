package bootstrap

import (
	"sync"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/config"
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

	var once, minimalOnce sync.Once
	var app, minimalApp *axon.Application
	var bootErr, minimalBootErr error
	bootWith := func(minimal bool, afterLoad func(*config.Config)) func() (*axon.Application, error) {
		return func() (*axon.Application, error) {
			bootOpts := opts
			bootOpts.ConfigPath = configPath
			if afterLoad != nil {
				prev := bootOpts.Configure
				bootOpts.Configure = func(cfg *config.Config) error {
					if prev != nil {
						if err := prev(cfg); err != nil {
							return err
						}
					}
					afterLoad(cfg)
					return nil
				}
			}
			if minimal {
				minimalOnce.Do(func() {
					minimalApp, minimalBootErr = bootstrapMinimal(bootOpts)
				})
				return minimalApp, minimalBootErr
			}
			once.Do(func() {
				app, bootErr = Bootstrap(bootOpts)
			})
			return app, bootErr
		}
	}
	boot := bootWith(false, nil)
	minimalBoot := bootWith(true, nil)
	// docs:generate writes JSON to stdout when --out is omitted; route boot
	// logs to stderr so the default output stays valid machine-readable JSON.
	docsBoot := bootWith(false, func(cfg *config.Config) { cfg.Log.Output = "stderr" })

	root.AddCommand(
		newServeCmd(boot),
		newMigrateCmd(minimalBoot),
		newMigrateRollbackCmd(minimalBoot),
		newMigrateStatusCmd(minimalBoot),
		newMigrateFreshCmd(minimalBoot),
		newRoutesCmd(minimalBoot),
		newDocsGenerateCmd(docsBoot),
		newKeygenCmd(),
		newSeedCmd(minimalBoot),
		newReencryptCmd(minimalBoot),
	)

	// Business commands register against the lazy boot closure (no eager boot).
	// Snapshot the tree first so commands added under existing parents are
	// wrapped too; each newly registered command gets a deferred teardown so a
	// command that calls boot() never leaks DB/Redis/logger resources.
	before := map[*cobra.Command]bool{}
	collectCommands(root, before)
	for _, cp := range opts.Commands {
		if err := cp.Register(root, boot); err != nil {
			return nil, err
		}
	}
	wrapNewCommands(root, before)
	return root, nil
}

// collectCommands records the whole command tree rooted at cmd.
func collectCommands(cmd *cobra.Command, seen map[*cobra.Command]bool) {
	if cmd == nil || seen[cmd] {
		return
	}
	seen[cmd] = true
	for _, child := range cmd.Commands() {
		collectCommands(child, seen)
	}
}

// wrapNewCommands adds deferred shutdownBooted to every command not present
// before business CommandProviders ran (RunE and legacy Run forms).
func wrapNewCommands(root *cobra.Command, before map[*cobra.Command]bool) {
	for _, child := range root.Commands() {
		wrapCommandTeardown(child, before)
	}
}

func wrapCommandTeardown(cmd *cobra.Command, before map[*cobra.Command]bool) {
	if cmd == nil {
		return
	}
	if !before[cmd] {
		if cmd.RunE != nil {
			orig := cmd.RunE
			cmd.RunE = func(c *cobra.Command, args []string) error {
				defer shutdownBooted()
				return orig(c, args)
			}
		}
		if cmd.Run != nil {
			orig := cmd.Run
			cmd.Run = func(c *cobra.Command, args []string) {
				defer shutdownBooted()
				orig(c, args)
			}
		}
	}
	// Always descend: a provider may attach new subcommands beneath a
	// pre-existing parent (e.g. an existing built-in command).
	for _, sub := range cmd.Commands() {
		wrapCommandTeardown(sub, before)
	}
}
