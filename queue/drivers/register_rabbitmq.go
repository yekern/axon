//go:build (!axon_core && !axon_no_rabbitmq) || axon_rabbitmq

package drivers

import "github.com/yekern/axon/queue/contract"

// RabbitMQDriver returns the built-in RabbitMQ driver for explicit registration.
func RabbitMQDriver() contract.Driver { return rabbitmqDriver{} }
