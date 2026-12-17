//go:build !axon_core

package sms

func defaultDrivers() []Driver {
	return []Driver{aliyunDriver{}, tencentDriver{}, huaweiDriver{}, logDriver{}}
}
