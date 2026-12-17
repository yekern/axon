//go:build (!axon_core && !axon_no_sms_aliyun) || axon_sms_aliyun

package drivers

import "github.com/yekern/axon/sms/driver"

// AliyunDriver returns the built-in Aliyun SMS driver.
func AliyunDriver() driver.Driver { return aliyunDriver{} }
