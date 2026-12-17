package queue

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/yekern/axon/config"
)

// CheckProduction disallows a cloud/standalone driver without an instance in
// production, so the no-instance mock never silently drops real messages.
func CheckProduction(cfg config.QueueConfig, env string) error {
	if err := validateRocketMQProbeMode(cfg.RocketMQ.ProbeMode); err != nil {
		return err
	}
	if env != "production" {
		return nil
	}
	switch cfg.Driver {
	case "sync":
		return errors.New("queue: driver \"sync\" is for development/testing only; use a real queue driver in production")
	case "rocketmq":
		if strings.TrimSpace(cfg.RocketMQ.Endpoint) == "" {
			return fmt.Errorf("queue: driver %q has no endpoint; production requires a real instance", cfg.Driver)
		}
		ak := strings.TrimSpace(cfg.RocketMQ.AccessKey)
		sk := strings.TrimSpace(cfg.RocketMQ.SecretKey)
		if (ak == "") != (sk == "") {
			return fmt.Errorf("queue: driver %q requires access_key and secret_key to be configured together (credentials are half-configured)", cfg.Driver)
		}
	case "rabbitmq":
		if strings.TrimSpace(cfg.RabbitMQ.URL) == "" {
			return fmt.Errorf("queue: driver %q has no url; production requires a real instance", cfg.Driver)
		}
	case "nsq":
		if err := validateNSQDAddresses(cfg.NSQ.NSQD); err != nil {
			return fmt.Errorf("queue: driver %q: %w", cfg.Driver, err)
		}
	}
	return nil
}

// validateNSQDAddresses requires at least one real host:port NSQD address.
func validateNSQDAddresses(addrs []string) error {
	if len(addrs) == 0 {
		return errors.New("no nsqd; production requires a real instance")
	}
	for _, raw := range addrs {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			return errors.New("invalid nsqd list: empty address")
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || strings.TrimSpace(host) == "" {
			return fmt.Errorf("invalid nsqd address %q (want host:port)", raw)
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("invalid nsqd address %q (invalid port)", raw)
		}
	}
	return nil
}
