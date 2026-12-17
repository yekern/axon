//go:build (!axon_core && !axon_no_mail_tencent) || axon_mail_tencent

package drivers

import "github.com/yekern/axon/mail/driver"

// TencentDriver returns the built-in Tencent SES driver.
func TencentDriver() driver.Driver { return tencentDriver{} }
