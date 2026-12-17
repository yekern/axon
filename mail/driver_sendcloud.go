//go:build (!axon_core && !axon_no_mail_sendcloud) || axon_mail_sendcloud

package mail

import "github.com/yekern/axon/mail/drivers"

// SendCloudDriver returns the built-in SendCloud driver for explicit registration.
func SendCloudDriver() Driver { return drivers.SendCloudDriver() }

func init() { registerBuiltin(SendCloudDriver()) }
