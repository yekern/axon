package filesystem

import "github.com/yekern/axon/config"

// Driver constructs a disk from its config. Name returns the value matched
// against the config's `driver` field; built-ins come from defaultDrivers and
// framework users inject custom drivers via bootstrap.Options.FilesystemDrivers
// — interface injection instead of a global string registry (Laravel-for-Go).
type Driver interface {
	Name() string
	Open(cfg config.StorageDisk, baseURL string) (Storage, error)
}

// Built-in drivers.

type localDriver struct{}

func (localDriver) Name() string { return "local" }
func (localDriver) Open(cfg config.StorageDisk, baseURL string) (Storage, error) {
	return newLocal(cfg, baseURL), nil
}

type s3Driver struct{}

func (s3Driver) Name() string { return "s3" }
func (s3Driver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newS3(cfg)
}

type ossDriver struct{}

func (ossDriver) Name() string { return "oss" }
func (ossDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newOSS(cfg)
}

type cosDriver struct{}

func (cosDriver) Name() string { return "cos" }
func (cosDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newCOS(cfg)
}

type obsDriver struct{}

func (obsDriver) Name() string { return "obs" }
func (obsDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newOBS(cfg)
}

type kodoDriver struct{}

func (kodoDriver) Name() string { return "kodo" }
func (kodoDriver) Open(cfg config.StorageDisk, _ string) (Storage, error) {
	return newKodo(cfg)
}

// defaultDrivers returns the built-in drivers.
func defaultDrivers() []Driver {
	return []Driver{localDriver{}, s3Driver{}, ossDriver{}, cosDriver{}, obsDriver{}, kodoDriver{}}
}

// mergeDrivers overlays custom drivers over builtins; a custom driver with the
// same Name replaces the built-in.
func mergeDrivers(builtin, custom []Driver) []Driver {
	if len(custom) == 0 {
		return builtin
	}
	byName := make(map[string]Driver, len(builtin)+len(custom))
	for _, d := range builtin {
		byName[d.Name()] = d
	}
	for _, d := range custom {
		byName[d.Name()] = d
	}
	out := make([]Driver, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	return out
}
