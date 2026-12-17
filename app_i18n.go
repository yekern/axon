package axon

import "github.com/yekern/axon/i18n"

// I18n returns the localization manager, or nil before bootstrap.
func (a *Application) I18n() *i18n.Manager { return a.i18n }

// SetI18n stores the assembled localization manager.
func (a *Application) SetI18n(m *i18n.Manager) error {
	return a.setNonCoreDependency("i18n", func() { a.i18n = m })
}
