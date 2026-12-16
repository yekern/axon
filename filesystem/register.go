package filesystem

import (
	"sync"

	"github.com/yekern/axon/config"
)

// DriverFactory constructs a disk from its config. baseURL is the public base
// URL (app.url), used only by drivers that serve from the app itself.
type DriverFactory func(d config.StorageDisk, baseURL string) (Storage, error)

// driverRegistry maps driver names to factories. Built-in drivers register in
// init(); framework users add their own via RegisterDriver (matching the
// database/sql.Register pattern, and the sms/mail "driver registry" convention).
var driverRegistry = struct {
	sync.RWMutex
	m map[string]DriverFactory
}{m: make(map[string]DriverFactory)}

// RegisterDriver registers a custom disk driver. Call it from an init() or
// before bootstrap. It panics on a duplicate name (a programming error),
// matching database/sql.Register semantics.
func RegisterDriver(name string, f DriverFactory) {
	driverRegistry.Lock()
	defer driverRegistry.Unlock()
	if _, dup := driverRegistry.m[name]; dup {
		panic("filesystem: driver " + name + " already registered")
	}
	driverRegistry.m[name] = f
}

func init() {
	RegisterDriver("local", func(d config.StorageDisk, baseURL string) (Storage, error) {
		return newLocal(d, baseURL), nil
	})
	RegisterDriver("s3", func(d config.StorageDisk, _ string) (Storage, error) {
		return newS3(d)
	})
	RegisterDriver("oss", func(d config.StorageDisk, _ string) (Storage, error) {
		return newOSS(d)
	})
	RegisterDriver("cos", func(d config.StorageDisk, _ string) (Storage, error) {
		return newCOS(d)
	})
	RegisterDriver("obs", func(d config.StorageDisk, _ string) (Storage, error) {
		return newOBS(d)
	})
	RegisterDriver("kodo", func(d config.StorageDisk, _ string) (Storage, error) {
		return newKodo(d)
	})
}
