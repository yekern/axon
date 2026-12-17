//go:build (!axon_core && !axon_no_obs) || axon_obs

package filesystem

import (
	"errors"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
	"github.com/yekern/axon/filesystem/drivers"
)

type obsStorage = drivers.OBSStorage

// OBSDriver returns the built-in Huawei OBS driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func OBSDriver() Driver { return drivers.OBSDriver() }

func newOBS(d config.StorageDisk) (Storage, error) {
	s, err := OBSDriver().Open(d, "")
	if errors.Is(err, driver.ErrNoCredentials) {
		return newMemory(d.Domain), nil
	}
	return s, err
}

func init() { registerBuiltin(OBSDriver()) }
