//go:build (!axon_core && !axon_no_obs) || axon_obs

package drivers

import "github.com/yekern/axon/filesystem/driver"

// OBSDriver returns the built-in Huawei OBS driver for explicit registration.
func OBSDriver() driver.Driver { return obsDriver{} }

// OBSStorage exposes the concrete OBS storage type through a stable alias.
type OBSStorage = obsStorage
