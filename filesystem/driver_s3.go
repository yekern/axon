//go:build (!axon_core && !axon_no_s3) || axon_s3

package filesystem

// S3Driver returns the built-in S3-compatible driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func S3Driver() Driver { return s3Driver{} }

func init() { registerBuiltin(S3Driver()) }
