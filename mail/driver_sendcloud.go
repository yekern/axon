//go:build (!axon_core && !axon_no_mail_sendcloud) || axon_mail_sendcloud

package mail

func SendCloudDriver() Driver { return sendcloudDriver{} }

func init() { registerBuiltin(SendCloudDriver()) }
