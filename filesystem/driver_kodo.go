//go:build (!axon_core && !axon_no_kodo) || axon_kodo

package filesystem

import (
	"errors"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
	"github.com/yekern/axon/filesystem/drivers"
)

type kodoStorage = drivers.KodoStorage

// KodoDriver returns the built-in Qiniu Kodo driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func KodoDriver() Driver { return drivers.KodoDriver() }

func newKodo(d config.StorageDisk) (Storage, error) {
	s, err := KodoDriver().Open(d, "")
	if errors.Is(err, driver.ErrNoCredentials) {
		return newMemory(d.Domain), nil
	}
	return s, err
}

func init() { registerBuiltin(KodoDriver()) }
