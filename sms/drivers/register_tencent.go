//go:build (!axon_core && !axon_no_sms_tencent) || axon_sms_tencent

package drivers

import "github.com/yekern/axon/sms/driver"

// TencentDriver returns the built-in Tencent SMS driver.
func TencentDriver() driver.Driver { return tencentDriver{} }
