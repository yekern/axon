//go:build (!axon_core && !axon_no_sms_tencent) || axon_sms_tencent

package sms

func TencentDriver() Driver { return tencentDriver{} }

func init() { registerBuiltin(TencentDriver()) }
