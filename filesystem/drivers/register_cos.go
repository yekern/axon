//go:build (!axon_core && !axon_no_cos) || axon_cos

package drivers

import "github.com/yekern/axon/filesystem/driver"

// COSDriver returns the built-in Tencent COS driver for explicit registration.
func COSDriver() driver.Driver { return cosDriver{} }

// COSStorage exposes the concrete COS storage type through a stable alias.
type COSStorage = cosStorage
