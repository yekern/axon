//go:build (!axon_core && !axon_no_mail_tencent) || axon_mail_tencent

package mail

func TencentDriver() Driver { return tencentDriver{} }

func init() { registerBuiltin(TencentDriver()) }
