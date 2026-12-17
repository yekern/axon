package axon

import "github.com/yekern/axon/sms"

// SMS returns the SMS sender, or nil before bootstrap.
func (a *Application) SMS() sms.Sender { return a.sms }

// SetSMS stores the assembled SMS sender.
func (a *Application) SetSMS(s sms.Sender) error {
	return a.setNonCoreDependency("sms", func() { a.sms = s })
}
