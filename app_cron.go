package axon

import "github.com/yekern/axon/cron"

// Cron returns the job scheduler, or nil before bootstrap.
func (a *Application) Cron() *cron.Scheduler { return a.cron }

// SetCron stores the assembled scheduler.
func (a *Application) SetCron(s *cron.Scheduler) error {
	return a.setNonCoreDependency("cron", func() { a.cron = s })
}
