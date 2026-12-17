//go:build !axon_core

package filesystem

// defaultDrivers returns all bundled built-in drivers (core plus cloud SDK
// drivers). Build with -tags axon_core to exclude cloud SDKs.
func defaultDrivers() []Driver {
	return []Driver{localDriver{}, s3Driver{}, ossDriver{}, cosDriver{}, obsDriver{}, kodoDriver{}}
}
