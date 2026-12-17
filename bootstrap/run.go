package bootstrap

import (
	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/bootflow"
	"github.com/yekern/axon/bootstrap/internal/cli"
	"github.com/yekern/axon/config"
)

// Run builds the command tree (built-in serve/migrate/routes:list/key:generate
// plus injected business commands) and executes it. This is the entrypoint a
// generated project's main.go calls (core-architecture §3 step 8).
func Run(opts Options) error {
	return cli.Run(cliParams(opts))
}

// NewRootCommand builds the command tree with the lazy-boot callbacks supplied
// by the public bootstrap facade. The implementation lives in internal/cli.
func NewRootCommand(opts Options) (*cobra.Command, error) {
	return cli.NewRootCommand(cliParams(opts))
}

func cliParams(opts Options) cli.Params {
	return cli.Params{
		Name:       opts.Name,
		Version:    opts.Version,
		ConfigPath: opts.ConfigPath,
		Commands:   opts.Commands,
		Boot: func(configPath string, minimal bool, afterLoad func(*config.Config)) (*axon.Application, error) {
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
				return bootflow.Bootstrap(bootOpts, bootflow.ProfileMinimal)
			}
			return bootflow.Bootstrap(bootOpts, bootflow.ProfileFull)
		},
	}
}
