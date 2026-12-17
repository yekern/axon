package router

import "github.com/yekern/axon/i18n"

// T translates msgID using the request's current language. Falls back to the
// msgID itself when no i18n manager is wired (or the key is untranslated).
func (c *Context) T(msgID string, args ...any) string {
	if c.router == nil || c.router.i18n == nil {
		return msgID
	}
	return c.router.i18n.T(c.Request.Context(), msgID, args...)
}

// Lang returns the request's current language.
func (c *Context) Lang() string {
	return i18n.LangFromContext(c.Request.Context())
}

// SetLang overrides the request language (e.g. after auth, from the user's
// profile). The lang middleware resolves the initial value; this sets it
// explicitly afterwards (i18n.md §2).
func (c *Context) SetLang(lang string) {
	c.Request = c.Request.WithContext(i18n.WithLang(c.Request.Context(), lang))
}
