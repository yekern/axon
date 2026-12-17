//go:build axon_core

package mail

func defaultDrivers() []Driver {
	return []Driver{smtpDriver{}, logDriver{}}
}
