package axon

import (
	"gorm.io/gorm"

	"github.com/yekern/axon/database"
)

// Database returns the multi-connection manager, or nil before bootstrap.
func (a *Application) Database() *database.Manager { return a.db }

// SetDatabase stores the assembled database manager. Provider-phase overrides
// are allowed, but already-constructed cache/queue components keep their
// original connection; runtime replacement after Seal is rejected.
func (a *Application) SetDatabase(m *database.Manager) error {
	return a.setCoreDependency("database", func() { a.db = m })
}

// DB returns the default gorm connection, or the named one when given.
func (a *Application) DB(name ...string) *gorm.DB {
	if a.db == nil {
		return nil
	}
	return a.db.DB(name...)
}
