package filesystem

// builtinDrivers contains the core drivers always compiled in. Optional cloud
// drivers register themselves from their build-tagged driver_*.go files; use
// axon_core for core-only builds or axon_no_<driver>/axon_<driver> tags for
// fine-grained selection.
var builtinDrivers = []Driver{localDriver{}}

func registerBuiltin(d Driver) {
	if d != nil {
		builtinDrivers = append(builtinDrivers, d)
	}
}

// defaultDrivers returns a copy of the compiled-in built-in drivers.
func defaultDrivers() []Driver {
	out := make([]Driver, len(builtinDrivers))
	copy(out, builtinDrivers)
	return out
}
