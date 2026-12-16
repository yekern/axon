package axon

import (
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/filesystem"
)

// Filesystem returns the multi-disk storage manager, or nil before the storage
// provider has booted.
func (a *Application) Filesystem() *filesystem.Filesystem {
	fs, err := container.Resolve[*filesystem.Filesystem](a.container, "filesystem")
	if err != nil {
		return nil
	}
	return fs
}
