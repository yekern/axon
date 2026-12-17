// Package pathmatch contains pure route path normalization and parameter
// substitution helpers. It must not import the public router facade.
package pathmatch

import (
	"fmt"
	"net/url"
	"strings"
)

// NormalizePattern replaces :name/*name wildcards with a canonical placeholder
// so paths that differ only in parameter names map to one preflight route.
func NormalizePattern(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if (path[i] == ':' || path[i] == '*') && (i == 0 || path[i-1] == '/') {
			b.WriteByte(path[i])
			for i+1 < len(path) && path[i+1] != '/' {
				i++
			}
			b.WriteByte('_')
			continue
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

// FillParams replaces :name and *name placeholders with params values.
func FillParams(pattern string, params map[string]string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(pattern); {
		ch := pattern[i]
		if ch != ':' && ch != '*' {
			b.WriteByte(ch)
			i++
			continue
		}
		j := i + 1
		for j < len(pattern) && pattern[j] != '/' {
			j++
		}
		name := pattern[i+1 : j]
		v, ok := params[name]
		if !ok {
			return "", fmt.Errorf("router: missing param %q for %q", name, pattern)
		}
		if ch == ':' {
			if strings.Contains(v, "/") {
				return "", fmt.Errorf("router: param %q value must not contain '/'", name)
			}
			b.WriteString(url.PathEscape(v))
		} else {
			for k, seg := range strings.Split(v, "/") {
				if k > 0 {
					b.WriteByte('/')
				}
				b.WriteString(url.PathEscape(seg))
			}
		}
		i = j
	}
	return b.String(), nil
}
