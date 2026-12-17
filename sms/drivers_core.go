//go:build axon_core

package sms

func defaultDrivers() []Driver {
	return []Driver{logDriver{}}
}
