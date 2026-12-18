// Package cli owns the built-in Cobra command tree, lazy boot wiring and
// command teardown wrapping. It does not import the public bootstrap package.
package cli

import (
	"sync"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/reencrypt"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/config"
)

// BootFunc boots one Application for a command. minimal selects the minimal
// boot profile; afterLoad runs after configuration load and Configure.
type BootFunc func(configPath string, minimal bool, afterLoad func(*config.Config)) (*axon.Application, error)

// Params contains the explicit dependencies the command tree needs. Boot and
// Shutdown are injected by the public bootstrap facade.
type Params struct {
	Name       string
	Version    string
	ConfigPath string
	Commands   []axon.CommandProvider
	Boot       BootFunc
	Shutdown   func()
}

// Run builds the command tree and executes it.
func Run(p Params) error {
	root, err := NewRootCommand(p)
	if err != nil {
		return err
	}
	return root.Execute()
}

// NewRootCommand builds the root command with a lazy-booted app: commands that
// need the composition root call boot() inside their RunE (after cobra parses
// --config). key:generate and business commands that never call boot() stay
// standalone. The app is booted at most once (sync.Once).
func NewRootCommand(p Params) (*cobra.Command, error) {
	version := p.Version
	if version == "" {
		version = "dev"
	}
	root := &cobra.Command{
		Use:           p.Name,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	// Seed the flag from Params.ConfigPath so the documented default is
	// preserved when --config is omitted; the flag still wins when supplied.
	configPath := p.ConfigPath
	root.PersistentFlags().StringVar(&configPath, "config", configPath, "config file path (default ./config.toml)")

	var once, minimalOnce sync.Once
	var app, minimalApp *axon.Application
	var bootErr, minimalBootErr error
	bootWith := func(minimal bool, afterLoad func(*config.Config)) func() (*axon.Application, error) {
		return func() (*axon.Application, error) {
			if minimal {
				minimalOnce.Do(func() {
					if p.Boot == nil {
						minimalBootErr = errBootUnconfigured
						return
					}
					minimalApp, minimalBootErr = p.Boot(configPath, true, afterLoad)
				})
				return minimalApp, minimalBootErr
			}
			once.Do(func() {
				if p.Boot == nil {
					bootErr = errBootUnconfigured
					return
				}
				app, bootErr = p.Boot(configPath, false, afterLoad)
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
		newKeygenCmd(func() string { return configPath }),
		newSeedCmd(minimalBoot),
		reencrypt.NewCommand(minimalBoot),
		newVersionCmd(p.Name, version),
	)

	// Business commands register against the lazy boot closure (no eager boot).
	// Snapshot the tree first so commands added under existing parents are
	// wrapped too; each newly registered command gets a deferred teardown so a
	// command that calls boot() never leaks DB/Redis/logger resources.
	before := map[*cobra.Command]bool{}
	collectCommands(root, before)
	for _, cp := range p.Commands {
		if err := cp.Register(root, boot); err != nil {
			return nil, err
		}
	}
	shutdown := p.Shutdown
	if shutdown == nil {
		shutdown = runtime.ShutdownBooted
	}
	wrapNewCommands(root, before, shutdown)
	return root, nil
}

var errBootUnconfigured = &bootUnconfiguredError{}

type bootUnconfiguredError struct{}

func (*bootUnconfiguredError) Error() string { return "cli: boot function is not configured" }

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

// wrapNewCommands adds deferred teardown to every command not present before
// business CommandProviders ran (RunE and legacy Run forms).
func wrapNewCommands(root *cobra.Command, before map[*cobra.Command]bool, shutdown func()) {
	for _, child := range root.Commands() {
		wrapCommandTeardown(child, before, shutdown)
	}
}

func wrapCommandTeardown(cmd *cobra.Command, before map[*cobra.Command]bool, shutdown func()) {
	if cmd == nil {
		return
	}
	if !before[cmd] {
		if cmd.RunE != nil {
			orig := cmd.RunE
			cmd.RunE = func(c *cobra.Command, args []string) error {
				defer shutdown()
				return orig(c, args)
			}
		}
		if cmd.Run != nil {
			orig := cmd.Run
			cmd.Run = func(c *cobra.Command, args []string) {
				defer shutdown()
				orig(c, args)
			}
		}
	}
	// Always descend: a provider may attach new subcommands beneath a
	// pre-existing parent (e.g. an existing built-in command).
	for _, sub := range cmd.Commands() {
		wrapCommandTeardown(sub, before, shutdown)
	}
}
