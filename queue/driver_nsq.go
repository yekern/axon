//go:build (!axon_core && !axon_no_nsq) || axon_nsq

package queue

func NSQDriver() Driver { return nsqDriver{} }

func init() { registerBuiltin(NSQDriver()) }
