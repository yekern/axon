//go:build (!axon_core && !axon_no_sms_aliyun) || axon_sms_aliyun

package sms

func AliyunDriver() Driver { return aliyunDriver{} }

func init() { registerBuiltin(AliyunDriver()) }
