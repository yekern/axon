package middleware

import (
	"github.com/yekern/axon/router"
	"golang.org/x/text/language"
)

// Lang resolves the request language into the Context: ?lang= → Accept-Language
// → default (i18n.md §2). A later c.SetLang (from a user profile, post-auth)
// overrides this initial value.
func Lang(defaultLang string) router.MiddlewareFunc {
	return func(c *router.Context) {
		c.SetLang(resolveLang(c, defaultLang))
		c.Next()
	}
}

func resolveLang(c *router.Context, defaultLang string) string {
	if l := c.Query("lang"); l != "" {
		return l
	}
	if al := c.GetHeader("Accept-Language"); al != "" {
		if tag := parseAcceptLanguage(al); tag != "" {
			return tag
		}
	}
	return defaultLang
}

// parseAcceptLanguage returns the base subtag of the highest-priority language
// in an Accept-Language header (e.g. "zh" from "zh-CN,zh;q=0.9,en;q=0.8").
func parseAcceptLanguage(h string) string {
	tags, _, err := language.ParseAcceptLanguage(h)
	if err != nil || len(tags) == 0 {
		return ""
	}
	base, _ := tags[0].Base()
	return base.String()
}
