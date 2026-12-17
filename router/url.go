package router

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// URLGenerator builds URLs from named routes (core-architecture §4.4).
// Signed/Validate (HMAC-signed URLs) are deferred to T16.
type URLGenerator struct {
	router  *Router
	baseURL string // app.url; empty → derive from the request
	req     *http.Request
}

// To returns the relative path for a named route, filling :param/*param
// placeholders from params. Unknown route or missing parameter → error.
func (u *URLGenerator) To(name string, params map[string]string) (string, error) {
	if u.router == nil {
		return "", fmt.Errorf("router: no router bound")
	}
	rt, ok := u.router.routeByName(name)
	if !ok {
		return "", fmt.Errorf("router: route %q not found", name)
	}
	return fillParams(rt.path, params)
}

// ToAbsolute returns the absolute URL for a named route (app.url, or
// scheme+host derived from the request when app.url is empty).
func (u *URLGenerator) ToAbsolute(name string, params map[string]string) (string, error) {
	path, err := u.To(name, params)
	if err != nil {
		return "", err
	}
	return u.base() + path, nil
}

func (u *URLGenerator) base() string {
	if u.baseURL != "" {
		return strings.TrimRight(u.baseURL, "/")
	}
	scheme, host := "http", ""
	if u.req != nil {
		if u.req.URL != nil && u.req.URL.Scheme != "" {
			scheme = u.req.URL.Scheme
		} else if u.req.TLS != nil {
			scheme = "https"
		}
		host = u.req.Host
	}
	return scheme + "://" + host
}

// routeByName finds a route by logical name.
func (r *Router) routeByName(name string) (*Route, bool) {
	if name == "" {
		return nil, false // unnamed routes must never match an empty name
	}
	for _, rt := range r.routes {
		if rt.name == name {
			return rt, true
		}
	}
	return nil, false
}

// fillParams replaces :name and *name placeholders with params values.
func fillParams(pattern string, params map[string]string) (string, error) {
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
			// A :param is a single path segment. net/http decodes %2F back into
			// '/' before gin matches (UseRawPath is off), so reject '/' outright:
			// escaping alone would still let the value change route segments.
			if strings.Contains(v, "/") {
				return "", fmt.Errorf("router: param %q value must not contain '/'", name)
			}
			b.WriteString(url.PathEscape(v))
		} else {
			// A *param is a catch-all: preserve '/' boundaries but escape each
			// segment.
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
