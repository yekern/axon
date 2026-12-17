//go:build (!axon_core && !axon_no_mail_aliyun) || axon_mail_aliyun

package drivers

import "github.com/yekern/axon/mail/driver"

// AliyunDriver returns the built-in Aliyun DirectMail driver.
func AliyunDriver() driver.Driver { return aliyunDriver{} }
