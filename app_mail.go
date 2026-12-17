package axon

import "github.com/yekern/axon/mail"

// Mailer returns the mail sender, or nil before bootstrap.
func (a *Application) Mailer() mail.Mailer { return a.mailer }

// SetMailer stores the assembled mail sender.
func (a *Application) SetMailer(m mail.Mailer) error {
	return a.setNonCoreDependency("mailer", func() { a.mailer = m })
}
