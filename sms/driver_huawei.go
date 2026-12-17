//go:build (!axon_core && !axon_no_sms_huawei) || axon_sms_huawei

package sms

import "github.com/yekern/axon/sms/drivers"

// HuaweiDriver returns the built-in Huawei SMS driver for explicit registration.
func HuaweiDriver() Driver { return drivers.HuaweiDriver() }

func init() { registerBuiltin(HuaweiDriver()) }
