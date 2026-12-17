//go:build (!axon_core && !axon_no_sms_aliyun) || axon_sms_aliyun

package sms

import "github.com/yekern/axon/sms/drivers"

// AliyunDriver returns the built-in Aliyun SMS driver for explicit registration.
func AliyunDriver() Driver { return drivers.AliyunDriver() }

func init() { registerBuiltin(AliyunDriver()) }
