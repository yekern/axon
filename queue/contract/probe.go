package contract

import (
	"fmt"
	"strings"
)

const (
	// RocketMQProbeUnverified is the default fail-closed probe strategy.
	RocketMQProbeUnverified = "unverified"
	// RocketMQProbeNameserver is an explicit opt-in TCP reachability check.
	RocketMQProbeNameserver = "nameserver"
)

func NormalizeRocketMQProbeMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return RocketMQProbeUnverified
	}
	return mode
}

func ValidateRocketMQProbeMode(mode string) error {
	switch NormalizeRocketMQProbeMode(mode) {
	case RocketMQProbeUnverified, RocketMQProbeNameserver:
		return nil
	default:
		return fmt.Errorf("queue: invalid queue.rocketmq.probe_mode %q (want unverified or nameserver)", mode)
	}
}
