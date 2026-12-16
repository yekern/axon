package filesystem

import (
	"fmt"
	"sort"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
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
func New(cfg config.StorageConfig, baseURL string) (*Filesystem, error) {
	def := cfg.Default
	if def == "" {
		def = "local"
	}
	disks := make(map[string]Storage, len(cfg.Disks))
	for name, d := range cfg.Disks {
		s, err := newDisk(d, baseURL)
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

// Disk returns the named disk.
func (f *Filesystem) Disk(name string) (Storage, error) {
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

func newDisk(d config.StorageDisk, baseURL string) (Storage, error) {
	driverRegistry.RLock()
	f, ok := driverRegistry.m[d.Driver]
	driverRegistry.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unsupported driver %q", d.Driver)
	}
	return f(d, baseURL)
}

// Provider registers the Filesystem singleton (core §2 builtins, row 12).
// Boot is a no-op: drivers connect lazily, and a cloud disk must not block
// startup when unreachable.
func Provider() container.Provider { return &provider{} }

type provider struct{}

func (p *provider) Name() string { return "storage" }

func (p *provider) Register(app container.Application) error {
	cfg := app.Config()
	// Production must never silently fall back to an in-memory mock for a
	// cloud disk missing credentials — that loses data on restart.
	if cfg.App.Env == "production" {
		for name, d := range cfg.Storage.Disks {
			if isCloudDriver(d.Driver) {
				if ak, sk := diskCredentials(d); ak == "" || sk == "" {
					return fmt.Errorf("filesystem: cloud disk %q (%s) has no credentials; production requires real credentials", name, d.Driver)
				}
			}
		}
	}
	fs, err := New(cfg.Storage, cfg.App.URL)
	if err != nil {
		return err
	}
	return app.Container().Instance("filesystem", fs)
}

func (p *provider) Boot(container.Application) error { return nil }
