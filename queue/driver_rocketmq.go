//go:build (!axon_core && !axon_no_rocketmq) || axon_rocketmq

package queue

import "github.com/yekern/axon/queue/drivers"

// RocketMQDriver returns the built-in RocketMQ driver for explicit registration.
func RocketMQDriver() Driver { return drivers.RocketMQDriver() }

func init() { registerBuiltin(RocketMQDriver()) }
