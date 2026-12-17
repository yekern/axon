//go:build (!axon_core && !axon_no_rocketmq) || axon_rocketmq

package queue

func RocketMQDriver() Driver { return rocketmqDriver{} }

func init() { registerBuiltin(RocketMQDriver()) }
