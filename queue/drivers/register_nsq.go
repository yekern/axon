//go:build (!axon_core && !axon_no_nsq) || axon_nsq

package drivers

import "github.com/yekern/axon/queue/contract"

// NSQDriver returns the built-in NSQ driver for explicit registration.
func NSQDriver() contract.Driver { return nsqDriver{} }
