package filesystem

import (
	"errors"
	"fmt"
	"sort"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/driver"
)

// Filesystem is the multi-disk manager: a default disk plus named disks,
// switched purely by configuration (storage.md §2).
type Filesystem struct {
	defaultDisk string
	disks       map[string]Storage
}

// New builds a Filesystem from config. Every configured disk is instantiated
// (cheaply, without connecting — the drivers connect lazily on first use) so a
// cloud disk left unreachable in local development never blocks startup.
// Extra drivers extend or override the built-ins (custom disk drivers).
func New(cfg config.StorageConfig, baseURL string, drivers ...Driver) (*Filesystem, error) {
	def := cfg.Default
	if def == "" {
		def = "local"
	}
	all := mergeDrivers(defaultDrivers(), drivers)
	disks := make(map[string]Storage, len(cfg.Disks))
	for name, d := range cfg.Disks {
		s, err := newDisk(d, baseURL, all)
		if err != nil {
			return nil, fmt.Errorf("storage: disk %q: %w", name, err)
		}
		disks[name] = s
	}
	if _, ok := disks[def]; !ok {
		return nil, fmt.Errorf("storage: default disk %q not configured", def)
	}
	return &Filesystem{defaultDisk: def, disks: disks}, nil
}

// Disk returns the named disk; an empty name selects the default disk.
func (f *Filesystem) Disk(name string) (Storage, error) {
	if name == "" {
		name = f.defaultDisk
	}
	s, ok := f.disks[name]
	if !ok {
		return nil, fmt.Errorf("storage: unknown disk %q", name)
	}
	return s, nil
}

// Default returns the default disk.
func (f *Filesystem) Default() Storage { return f.disks[f.defaultDisk] }

// Names returns the sorted disk names.
func (f *Filesystem) Names() []string {
	names := make([]string, 0, len(f.disks))
	for name := range f.disks {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func newDisk(d config.StorageDisk, baseURL string, drivers []Driver) (Storage, error) {
	for _, drv := range drivers {
		if drv.Name() == d.Driver {
			s, err := drv.Open(d, baseURL)
			if errors.Is(err, driver.ErrNoCredentials) {
				return newMemory(d.Domain), nil
			}
			return s, err
		}
	}
	return nil, fmt.Errorf("unsupported driver %q", d.Driver)
}

// CheckProduction disallows cloud disks without credentials in production, so
// a mistyped/missing credential never silently degrades to an in-memory mock.
// Bootstrap calls it before New.
func CheckProduction(cfg config.StorageConfig, env string) error {
	if env != "production" {
		return nil
	}
	for name, d := range cfg.Disks {
		if isCloudDriver(d.Driver) {
			if ak, sk := diskCredentials(d); ak == "" || sk == "" {
				return fmt.Errorf("filesystem: cloud disk %q (%s) has no credentials; production requires real credentials", name, d.Driver)
			}
		}
	}
	return nil
}
