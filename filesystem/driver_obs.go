//go:build (!axon_core && !axon_no_obs) || axon_obs

package filesystem

func OBSDriver() Driver { return obsDriver{} }

func init() { registerBuiltin(OBSDriver()) }
