//go:build (!axon_core && !axon_no_oss) || axon_oss

package filesystem

import (
	"errors"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
	"github.com/yekern/axon/filesystem/drivers"
)

type ossStorage = drivers.OSSStorage

// OSSDriver returns the built-in Aliyun OSS driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func OSSDriver() Driver { return drivers.OSSDriver() }

func newOSS(d config.StorageDisk) (Storage, error) {
	s, err := OSSDriver().Open(d, "")
	if errors.Is(err, driver.ErrNoCredentials) {
		return newMemory(d.Domain), nil
	}
	return s, err
}

func init() { registerBuiltin(OSSDriver()) }
