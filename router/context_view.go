package router

import (
	"bytes"
	"errors"
	nethttp "net/http"

	"github.com/yekern/axon/csrf"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/view"
)

// Render renders the named view template with data and writes it as an HTML
// response. The renderer is taken from the request KV (support.ViewKey,
// injected by bootstrap). Template failures respond with the ErrInternal
// envelope and log the underlying error.
func (c *Context) Render(name string, data any) {
	v, ok := c.Get(support.ViewKey)
	if !ok {
		e := *axonhttp.ErrInternal
		e.Err = errors.New("view: renderer not configured in request KV")
		c.Fail(&e)
		return
	}
	renderer, ok := v.(*view.Renderer)
	if !ok || renderer == nil {
		e := *axonhttp.ErrInternal
		e.Err = errors.New("view: renderer not configured in request KV")
		c.Fail(&e)
		return
	}
	req := &view.Request{
		Translate: func(msgID string, args ...any) string {
			if c.router == nil {
				return msgID
			}
			return c.T(msgID, args...)
		},
		URL: func(route string, params map[string]string) (string, error) {
			if c.router == nil {
				return "", errors.New("router: no router bound")
			}
			return c.URL().To(route, params)
		},
		CSRF: c.csrfToken,
	}
	var buf bytes.Buffer
	if err := renderer.RenderWith(&buf, name, data, req); err != nil {
		e := *axonhttp.ErrInternal
		e.Err = err
		c.Fail(&e)
		return
	}
	c.Data(nethttp.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

func (c *Context) csrfToken() string {
	s := c.Session()
	if s == nil {
		return ""
	}
	v, _ := s.Get(csrf.SessionKey)
	tok, _ := v.(string)
	// The view helper generates a token on demand (marking the session dirty so
	// the session middleware persists it). A token bound to a previous session
	// ID (Session.Regenerate in this same request) must rotate now, or a form
	// rendered after login would submit a stale token and get 403 on first POST.
	boundVal, _ := s.Get(csrf.SessionIDKey)
	bound, _ := boundVal.(string)
	if tok == "" || (bound != "" && bound != s.ID()) {
		tok = (&csrf.CSRF{}).Token()
		if tok == "" {
			return ""
		}
		s.Set(csrf.SessionKey, tok)
		s.Set(csrf.SessionIDKey, s.ID())
	}
	return tok
}
