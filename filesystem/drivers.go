package filesystem

import "github.com/yekern/axon/filesystem/driver"

// Driver constructs a disk from its config. Name returns the value matched
// against the config's `driver` field; built-ins come from defaultDrivers and
// framework users inject custom drivers via bootstrap.Options.FilesystemDrivers
// — interface injection instead of a global string registry (Laravel-for-Go).
type Driver = driver.Driver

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
