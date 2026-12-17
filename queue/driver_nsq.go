//go:build (!axon_core && !axon_no_nsq) || axon_nsq

package queue

import "github.com/yekern/axon/queue/drivers"

// NSQDriver returns the built-in NSQ driver for explicit registration.
func NSQDriver() Driver { return drivers.NSQDriver() }

func init() { registerBuiltin(NSQDriver()) }
