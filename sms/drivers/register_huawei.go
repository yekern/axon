//go:build (!axon_core && !axon_no_sms_huawei) || axon_sms_huawei

package drivers

import "github.com/yekern/axon/sms/driver"

// HuaweiDriver returns the built-in Huawei SMS driver.
func HuaweiDriver() driver.Driver { return huaweiDriver{} }
