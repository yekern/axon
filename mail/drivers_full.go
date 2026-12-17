//go:build !axon_core

package mail

func defaultDrivers() []Driver {
	return []Driver{smtpDriver{}, aliyunDriver{}, tencentDriver{}, sendcloudDriver{}, logDriver{}}
}
