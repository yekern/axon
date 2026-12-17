//go:build (!axon_core && !axon_no_s3) || axon_s3

package drivers

import "github.com/yekern/axon/filesystem/driver"

// S3Driver returns the built-in S3-compatible driver for explicit registration.
func S3Driver() driver.Driver { return s3Driver{} }

// S3Storage exposes the concrete S3 storage type through a stable alias.
type S3Storage = s3
