//go:build (!axon_core && !axon_no_oss) || axon_oss

package filesystem

func OSSDriver() Driver { return ossDriver{} }

func init() { registerBuiltin(OSSDriver()) }
