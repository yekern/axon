//go:build (!axon_core && !axon_no_sms_huawei) || axon_sms_huawei

package sms

func HuaweiDriver() Driver { return huaweiDriver{} }

func init() { registerBuiltin(HuaweiDriver()) }
