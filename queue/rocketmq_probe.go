package queue

import "github.com/yekern/axon/queue/contract"

const (
	// RocketMQProbeUnverified is the default fail-closed probe strategy.
	RocketMQProbeUnverified = contract.RocketMQProbeUnverified
	// RocketMQProbeNameserver is an explicit opt-in TCP reachability check.
	RocketMQProbeNameserver = contract.RocketMQProbeNameserver
)

func normalizeRocketMQProbeMode(mode string) string {
	return contract.NormalizeRocketMQProbeMode(mode)
}

func validateRocketMQProbeMode(mode string) error {
	return contract.ValidateRocketMQProbeMode(mode)
}
