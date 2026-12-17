//go:build (!axon_core && !axon_no_sms_tencent) || axon_sms_tencent

package sms

import "github.com/yekern/axon/sms/drivers"

// TencentDriver returns the built-in Tencent SMS driver for explicit registration.
func TencentDriver() Driver { return drivers.TencentDriver() }

func init() { registerBuiltin(TencentDriver()) }
