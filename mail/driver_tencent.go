//go:build (!axon_core && !axon_no_mail_tencent) || axon_mail_tencent

package mail

import "github.com/yekern/axon/mail/drivers"

// TencentDriver returns the built-in Tencent SES driver for explicit registration.
func TencentDriver() Driver { return drivers.TencentDriver() }

func init() { registerBuiltin(TencentDriver()) }
