package axon

import (
	"gorm.io/gorm"

	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
)

// Database returns the multi-connection manager, or nil before the database
// provider has booted.
func (a *Application) Database() *database.Manager {
	m, err := container.Resolve[*database.Manager](a.container, "database")
	if err != nil {
		return nil
	}
	return m
}

// DB returns the default gorm connection, or the named one when given.
func (a *Application) DB(name ...string) *gorm.DB {
	if m := a.Database(); m != nil {
		return m.DB(name...)
	}
	return nil
}
