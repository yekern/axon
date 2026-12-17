//go:build (!axon_core && !axon_no_cos) || axon_cos

package filesystem

func COSDriver() Driver { return cosDriver{} }

func init() { registerBuiltin(COSDriver()) }
