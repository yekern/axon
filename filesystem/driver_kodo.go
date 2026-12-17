//go:build (!axon_core && !axon_no_kodo) || axon_kodo

package filesystem

func KodoDriver() Driver { return kodoDriver{} }

func init() { registerBuiltin(KodoDriver()) }
