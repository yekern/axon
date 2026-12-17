//go:build (!axon_core && !axon_no_mail_sendcloud) || axon_mail_sendcloud

package drivers

import "github.com/yekern/axon/mail/driver"

// SendCloudDriver returns the built-in SendCloud driver.
func SendCloudDriver() driver.Driver { return sendcloudDriver{} }
