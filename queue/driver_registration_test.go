//go:build !axon_core && !axon_no_rocketmq && !axon_no_rabbitmq && !axon_no_nsq

package queue

import "testing"

func TestBuiltinDriverRegistration(t *testing.T) {
	names := map[string]bool{}
	for _, d := range defaultDrivers() {
		names[d.Name()] = true
	}
	for _, want := range []string{"redis", "database", "sync", "rocketmq", "rabbitmq", "nsq"} {
		if !names[want] {
			t.Fatalf("defaultDrivers missing %q: %v", want, names)
		}
	}
	for name, d := range map[string]Driver{
		"rocketmq": RocketMQDriver(), "rabbitmq": RabbitMQDriver(), "nsq": NSQDriver(),
	} {
		if d == nil || d.Name() != name {
			t.Fatalf("explicit constructor for %s = %v", name, d)
		}
	}
}
