//go:build axon_core

package filesystem

// defaultDrivers returns the core-only drivers available in an axon_core build.
// Cloud drivers can still be injected via Options.FilesystemDrivers.
func defaultDrivers() []Driver {
	return []Driver{localDriver{}}
}
