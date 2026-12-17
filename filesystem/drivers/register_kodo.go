//go:build (!axon_core && !axon_no_kodo) || axon_kodo

package drivers

import "github.com/yekern/axon/filesystem/driver"

// KodoDriver returns the built-in Qiniu Kodo driver for explicit registration.
func KodoDriver() driver.Driver { return kodoDriver{} }

// KodoStorage exposes the concrete Kodo storage type through a stable alias.
type KodoStorage = kodoStorage
