package axon

import "github.com/yekern/axon/filesystem"

// Filesystem returns the multi-disk storage manager, or nil before bootstrap.
func (a *Application) Filesystem() *filesystem.Filesystem { return a.filesystem }

// SetFilesystem stores the assembled storage manager.
func (a *Application) SetFilesystem(fs *filesystem.Filesystem) error {
	return a.setNonCoreDependency("filesystem", func() { a.filesystem = fs })
}
