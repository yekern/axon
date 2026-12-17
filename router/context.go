package router

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/support"
)

// Context wraps a single request. It embeds *gin.Context, so the full gin
// surface (including Set/Get/MustGet KV) is promoted. The same *Context
// instance is shared across an entire middleware/handler chain and reused
// across requests via a sync.Pool (core-architecture §4.1).
type Context struct {
	*gin.Context

	router *Router    // back-reference for URL generation (set by mountContext)
	mu     sync.Mutex // guards scopes
	scopes []string   // permission codes already passed this request (dedupe)
}

// reset rebinds the pooled Context to a fresh gin.Context.
func (c *Context) reset(gc *gin.Context) {
	c.Context = gc
	c.router = nil
	c.scopes = c.scopes[:0]
}

// RequestID returns the request id attached by the request-id middleware.
func (c *Context) RequestID() string {
	return logger.FromRequestID(c.Request.Context())
}

// Identity returns the authenticated principal, or nil when unauthenticated.
func (c *Context) Identity() *support.Identity {
	v, ok := c.Get(support.IdentityKey)
	if !ok {
		return nil
	}
	id, _ := v.(*support.Identity)
	return id
}

// HasScope reports whether the permission code has already passed this request
// (used by the authorizer to skip repeated checks).
func (c *Context) HasScope(perm string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.scopes {
		if s == perm {
			return true
		}
	}
	return false
}

// AddScope records a passed permission code (idempotent).
func (c *Context) AddScope(perm string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.scopes {
		if s == perm {
			return
		}
	}
	c.scopes = append(c.scopes, perm)
}

// QueryInt parses a query parameter as int.
func (c *Context) QueryInt(key string) (int, error) {
	return strconv.Atoi(c.Query(key))
}

// QueryIntDefault parses a query parameter as int, returning def on error.
func (c *Context) QueryIntDefault(key string, def int) int {
	v, err := c.QueryInt(key)
	if err != nil {
		return def
	}
	return v
}

// QueryInt64 parses a query parameter as int64.
func (c *Context) QueryInt64(key string) (int64, error) {
	return strconv.ParseInt(c.Query(key), 10, 64)
}

// ParamInt64 parses a path parameter as int64.
func (c *Context) ParamInt64(key string) (int64, error) {
	return strconv.ParseInt(c.Param(key), 10, 64)
}

// QueryBool parses a query parameter as bool.
func (c *Context) QueryBool(key string) (bool, error) {
	return strconv.ParseBool(c.Query(key))
}

// Input returns the first hit among query → form body → path parameter.
func (c *Context) Input(key string) string {
	if v, ok := c.GetQuery(key); ok {
		return v
	}
	if v, ok := c.GetPostForm(key); ok {
		return v
	}
	return c.Param(key)
}

// URL returns a URL generator bound to this request (named-route links).
func (c *Context) URL() *URLGenerator {
	base := ""
	if c.router != nil {
		base = c.router.baseURL
	}
	var req *http.Request
	if c.Context != nil {
		req = c.Request
	}
	return &URLGenerator{router: c.router, baseURL: base, req: req}
}

// RedirectToRoute redirects (302) to a named route. On an unknown route or
// missing parameter it falls back to "/".
func (c *Context) RedirectToRoute(name string, params map[string]string) {
	path, err := c.URL().To(name, params)
	if err != nil {
		path = "/"
	}
	c.Redirect(http.StatusFound, path)
}
