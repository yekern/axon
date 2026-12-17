//go:build (!axon_core && !axon_no_rabbitmq) || axon_rabbitmq

package queue

import "github.com/yekern/axon/queue/drivers"

// RabbitMQDriver returns the built-in RabbitMQ driver for explicit registration.
func RabbitMQDriver() Driver { return drivers.RabbitMQDriver() }

func init() { registerBuiltin(RabbitMQDriver()) }
