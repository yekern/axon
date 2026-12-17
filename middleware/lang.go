package middleware

import (
	"sort"
	"strconv"
	"strings"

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
	if l := normalizeLang(c.Query("lang")); l != "" {
		return l
	}
	if al := c.GetHeader("Accept-Language"); al != "" {
		if tag := parseAcceptLanguage(al); tag != "" {
			return tag
		}
	}
	return defaultLang
}

// normalizeLang canonicalizes a user-supplied language tag to its base
// subtag and rejects invalid/oversized input so arbitrary query strings are
// never carried into per-translation language parsing.
func normalizeLang(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 64 {
		return ""
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return ""
	}
	if base, conf := tag.Base(); conf != language.No {
		return base.String()
	}
	return tag.String()
}

// parseAcceptLanguage returns the base subtag of the highest-priority language
// in an Accept-Language header (e.g. "zh" from "zh-CN,zh;q=0.9,en;q=0.8").
// Malformed entries are skipped individually so one bad token does not discard
// the whole header.
func parseAcceptLanguage(h string) string {
	// Bound attacker-controlled header parsing; real Accept-Language values are
	// short, while an oversized header must not turn into large allocations.
	const maxAcceptLanguage = 2048
	if len(h) > maxAcceptLanguage {
		h = h[:maxAcceptLanguage]
	}
	type candidate struct {
		tag language.Tag
		q   float64
	}
	var cands []candidate
	for _, raw := range strings.Split(h, ",") {
		parts := strings.Split(raw, ";")
		tag, err := language.Parse(strings.TrimSpace(parts[0]))
		if err != nil {
			continue
		}
		q := 1.0
		for _, p := range parts[1:] {
			p = strings.TrimSpace(p)
			if len(p) > 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
				if v, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64); err == nil {
					q = v
				}
			}
		}
		if q <= 0 {
			continue
		}
		cands = append(cands, candidate{tag: tag, q: q})
	}
	if len(cands) == 0 {
		return ""
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].q > cands[j].q })
	base, _ := cands[0].tag.Base()
	return base.String()
}
