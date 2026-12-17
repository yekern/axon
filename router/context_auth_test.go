package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/support"
)

type ctxPost struct{ Owner string }

type ctxPolicy struct {
	calls int
	last  string
}

func (p *ctxPolicy) Authorize(id *support.Identity, action string, resource any) bool {
	p.calls++
	p.last = action
	post, ok := resource.(*ctxPost)
	return ok && action == "update" && post.Owner == id.UserID
}

type ctxAuthorizer struct {
	allow bool
	calls int
	req   []string
}

func (a *ctxAuthorizer) Check(_ *support.Identity, required []string) bool {
	a.calls++
	a.req = append([]string(nil), required...)
	return a.allow
}

type ctxOther struct{}

func TestContextCan(t *testing.T) {
	pol := &ctxPolicy{}
	auth.RegisterPolicy("ctxpost", pol)
	t.Cleanup(func() { auth.RegisterPolicy("ctxpost", nil) })

	az := &ctxAuthorizer{allow: true}
	r := newTestRouter(t)
	r.SetServices(func(c *Context) {
		c.Set(string(support.AuthorizerKey), az)
	})
	r.GET("/policy", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("update", &ctxPost{Owner: "u1"})))
	})
	r.GET("/policy-deny", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("update", &ctxPost{Owner: "u2"})))
	})
	r.GET("/fallback", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("post:update", &ctxOther{})))
	})
	r.GET("/anon", func(c *Context) {
		c.String(http.StatusOK, boolText(c.Can("update", &ctxPost{Owner: "u1"})))
	})

	// Policy path: resource-level decision, RBAC authorizer not consulted.
	w := doRequest(t, r, "GET", "/policy")
	if w.Body.String() != "true" {
		t.Fatalf("policy allow = %q", w.Body.String())
	}
	if pol.calls != 1 || pol.last != "update" {
		t.Fatalf("policy calls = %d last = %q", pol.calls, pol.last)
	}
	w = doRequest(t, r, "GET", "/policy-deny")
	if w.Body.String() != "false" {
		t.Fatalf("policy deny = %q", w.Body.String())
	}
	if az.calls != 0 {
		t.Fatalf("authorizer used on policy path: %d", az.calls)
	}

	// No policy for ctxOther -> RBAC fallback with action as permission code.
	w = doRequest(t, r, "GET", "/fallback")
	if w.Body.String() != "true" {
		t.Fatalf("fallback = %q", w.Body.String())
	}
	if az.calls != 1 || len(az.req) != 1 || az.req[0] != "post:update" {
		t.Fatalf("authorizer fallback = calls %d req %v", az.calls, az.req)
	}

	// Unauthenticated request -> false without invoking policy.
	callsBefore := pol.calls
	w = doRequest(t, r, "GET", "/anon")
	if w.Body.String() != "false" {
		t.Fatalf("anon = %q", w.Body.String())
	}
	if pol.calls != callsBefore {
		t.Fatal("policy called for anonymous request")
	}

	// Missing authorizer in KV: a matching Policy still decides, while an
	// unregistered resource falls back to nil authorizer -> deny.
	r2 := newTestRouter(t)
	r2.GET("/can-policy", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("update", &ctxPost{Owner: "u1"})))
	})
	r2.GET("/can-other", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("post:update", &ctxOther{})))
	})
	if w = doRequest(t, r2, "GET", "/can-policy"); w.Body.String() != "true" {
		t.Fatalf("missing authorizer + policy = %q, want true", w.Body.String())
	}
	if w = doRequest(t, r2, "GET", "/can-other"); w.Body.String() != "false" {
		t.Fatalf("missing authorizer + no policy = %q, want false", w.Body.String())
	}

	// Wrong-typed authorizer value in KV must not panic: policy still decides,
	// and an unregistered resource denies.
	r3 := newTestRouter(t)
	r3.SetServices(func(c *Context) {
		c.Set(string(support.AuthorizerKey), "not-an-authorizer")
	})
	r3.GET("/can-policy", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("update", &ctxPost{Owner: "u1"})))
	})
	r3.GET("/can-other", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("post:update", &ctxOther{})))
	})
	if w = doRequest(t, r3, "GET", "/can-policy"); w.Body.String() != "true" {
		t.Fatalf("wrong-typed authorizer + policy = %q, want true", w.Body.String())
	}
	if w = doRequest(t, r3, "GET", "/can-other"); w.Body.String() != "false" {
		t.Fatalf("wrong-typed authorizer + no policy = %q, want false", w.Body.String())
	}
}

type ctxErrorAuthorizer struct {
	allow bool
	err   error
	saw   any
}

func (a *ctxErrorAuthorizer) Check(*support.Identity, []string) bool { return a.allow }

func (a *ctxErrorAuthorizer) CheckContext(ctx context.Context, _ *support.Identity, _ []string) (bool, error) {
	a.saw = ctx.Value(ctxAuthTestKey{})
	return a.allow, a.err
}

type ctxAuthTestKey struct{}

func TestContextCanContext(t *testing.T) {
	az := &ctxErrorAuthorizer{allow: true}
	r := newTestRouter(t)
	r.SetServices(func(c *Context) {
		c.Set(string(support.AuthorizerKey), az)
	})
	r.GET("/allow", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.String(http.StatusOK, boolText(c.Can("read", &ctxOther{})))
	})
	r.GET("/deny", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		ok, err := c.CanContext(nil, "read", &ctxOther{})
		c.String(http.StatusOK, fmt.Sprintf("%v:%v", ok, err))
	})
	r.GET("/unavailable", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		ok, err := c.CanContext(nil, "read", &ctxOther{})
		c.String(http.StatusOK, fmt.Sprintf("%v:%v:%v", ok, errors.Is(err, auth.ErrAuthorizerUnavailable), c.Can("read", &ctxOther{})))
	})
	r.GET("/ctx", func(c *Context) {
		c.Set(string(support.IdentityKey), &support.Identity{UserID: "u1"})
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxAuthTestKey{}, "request-ctx-value"))
		ok, err := c.CanContext(nil, "read", &ctxOther{})
		c.String(http.StatusOK, fmt.Sprintf("%v:%v", ok, err))
	})

	if w := doRequest(t, r, "GET", "/allow"); w.Body.String() != "true" {
		t.Fatalf("Can allow = %q, want true", w.Body.String())
	}
	az.allow = false
	if w := doRequest(t, r, "GET", "/deny"); w.Body.String() != "false:<nil>" {
		t.Fatalf("CanContext deny = %q, want false:<nil>", w.Body.String())
	}
	az.err = auth.ErrAuthorizerUnavailable
	if w := doRequest(t, r, "GET", "/unavailable"); w.Body.String() != "false:true:false" {
		t.Fatalf("CanContext unavailable = %q, want false:true:false", w.Body.String())
	}
	az.err = nil
	az.allow = true
	if w := doRequest(t, r, "GET", "/ctx"); w.Body.String() != "true:<nil>" {
		t.Fatalf("CanContext request ctx = %q", w.Body.String())
	}
	if az.saw != "request-ctx-value" {
		t.Fatalf("authorizer saw request ctx value = %v, want request-ctx-value", az.saw)
	}
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
