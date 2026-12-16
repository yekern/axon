package bootstrap

import (
	"github.com/yekern/axon"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
)

// Options declares how to assemble the composition root. It is the single
// entrypoint a generated project's bootstrap package returns (mirroring
// Laravel Go's bootstrap.Options): a struct so future fields append without
// breaking existing call sites.
type Options struct {
	Name    string
	Version string
	// ConfigPath is the default TOML path; the --config flag overrides it.
	ConfigPath string
	// Providers are business providers registered after the framework builtins.
	Providers []container.Provider
	// Commands are business CLI commands registered onto the root command.
	Commands []axon.CommandProvider
	// Configure runs after TOML + env load and before providers Register/Boot,
	// allowing code-level config that a flat TOML cannot express — notably the
	// dynamic disk/connection maps (e.g. cfg.Storage.Disks["documents"] = …).
	// Values set here take precedence over the file and environment.
	Configure func(cfg *config.Config) error
}
