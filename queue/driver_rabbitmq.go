//go:build (!axon_core && !axon_no_rabbitmq) || axon_rabbitmq

package queue

func RabbitMQDriver() Driver { return rabbitmqDriver{} }

func init() { registerBuiltin(RabbitMQDriver()) }
