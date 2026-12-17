//go:build (!axon_core && !axon_no_oss) || axon_oss

package drivers

import "github.com/yekern/axon/filesystem/driver"

// OSSDriver returns the built-in Aliyun OSS driver for explicit registration.
func OSSDriver() driver.Driver { return ossDriver{} }

// OSSStorage exposes the concrete OSS storage type through a stable alias.
type OSSStorage = ossStorage
