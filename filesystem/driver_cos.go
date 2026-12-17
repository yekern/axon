//go:build (!axon_core && !axon_no_cos) || axon_cos

package filesystem

import (
	"errors"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
	"github.com/yekern/axon/filesystem/drivers"
)

type cosStorage = drivers.COSStorage

// COSDriver returns the built-in Tencent COS driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func COSDriver() Driver { return drivers.COSDriver() }

func newCOS(d config.StorageDisk) (Storage, error) {
	s, err := COSDriver().Open(d, "")
	if errors.Is(err, driver.ErrNoCredentials) {
		return newMemory(d.Domain), nil
	}
	return s, err
}

func init() { registerBuiltin(COSDriver()) }
