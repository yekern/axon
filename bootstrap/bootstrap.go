// Package bootstrap is the public composition-root facade: config → logger →
// providers → router (core-architecture §3). Internal lifecycle and bootflow
// packages hold the implementation; public shims keep the existing API.
package bootstrap

import (
	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/bootflow"
)

// Bootstrap builds the composition root (core §3): load config → logger →
// init logger → register providers → boot providers → assemble the router →
// validate. On any failure after resources are opened, it tears down whatever
// was started (close hooks + logger.Sync) so a failed boot never leaks pools,
// goroutines, or file handles.
func Bootstrap(opts Options) (*axon.Application, error) {
	return bootflow.Bootstrap(opts, bootflow.ProfileFull)
}

// bootstrapMinimal loads config/logger/database/router and lightweight provider
// scaffolding for maintenance commands (migrate/seed/routes:list) without
// connecting Redis or starting WebSocket/cron/notification/queue components.
func bootstrapMinimal(opts Options) (*axon.Application, error) {
	return bootflow.Bootstrap(opts, bootflow.ProfileMinimal)
}
