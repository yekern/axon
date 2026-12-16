package axon

import "github.com/yekern/axon/captcha"

// Captcha returns the captcha service, or nil before bootstrap.
func (a *Application) Captcha() captcha.Captcha { return a.captcha }

// SetCaptcha stores the assembled captcha service.
func (a *Application) SetCaptcha(c captcha.Captcha) { a.captcha = c }
