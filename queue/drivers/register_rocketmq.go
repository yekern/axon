//go:build (!axon_core && !axon_no_rocketmq) || axon_rocketmq

package drivers

import "github.com/yekern/axon/queue/contract"

// RocketMQDriver returns the built-in RocketMQ driver for explicit registration.
func RocketMQDriver() contract.Driver { return rocketmqDriver{} }
