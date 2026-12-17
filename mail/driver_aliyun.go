//go:build (!axon_core && !axon_no_mail_aliyun) || axon_mail_aliyun

package mail

func AliyunDriver() Driver { return aliyunDriver{} }

func init() { registerBuiltin(AliyunDriver()) }
