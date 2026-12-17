//go:build (!axon_core && !axon_no_mail_aliyun) || axon_mail_aliyun

package mail

import "github.com/yekern/axon/mail/drivers"

// AliyunDriver returns the built-in Aliyun DirectMail driver for explicit registration.
func AliyunDriver() Driver { return drivers.AliyunDriver() }

func init() { registerBuiltin(AliyunDriver()) }
