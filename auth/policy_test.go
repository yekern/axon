package auth_test

import (
	"context"
	"testing"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/support"
)

type post struct{ Owner string }

type box[T any] struct{ V T }

type concurrentPost struct{}

type allowPolicy struct{}

func (allowPolicy) Authorize(*support.Identity, string, any) bool { return true }

type policyFunc struct {
	fn    func(id *support.Identity, action string, resource any) bool
	calls int
	last  string
	got   any
}

func (p *policyFunc) Authorize(id *support.Identity, action string, resource any) bool {
	p.calls++
	p.last = action
	p.got = resource
	return p.fn(id, action, resource)
}

type stubAuthorizer struct {
	result  bool
	calls   int
	lastID  *support.Identity
	lastReq []string
}

func (s *stubAuthorizer) Check(id *support.Identity, required []string) bool {
	s.calls++
	s.lastID = id
	s.lastReq = append([]string(nil), required...)
	return s.result
}

func TestPolicy(t *testing.T) {
	fn := func(id *support.Identity, action string, resource any) bool {
		var p post
		switch r := resource.(type) {
		case post:
			p = r
		case *post:
			if r == nil {
				return false
			}
			p = *r
		case **post:
			if r == nil || *r == nil {
				return false
			}
			p = **r
		default:
			return false
		}
		return action == "update" && p.Owner == id.UserID
	}
	p := &policyFunc{fn: fn}
	auth.RegisterPolicy("post", p)
	t.Cleanup(func() { auth.RegisterPolicy("post", nil) })

	id := &support.Identity{UserID: "alice"}
	az := &stubAuthorizer{result: true}

	// Owner can update; policy handles the decision and RBAC is not consulted.
	if !auth.Can(id, az, "update", post{Owner: "alice"}) {
		t.Fatal("owner should be allowed by policy")
	}
	if p.calls != 1 || p.last != "update" {
		t.Fatalf("policy calls = %d, last action = %q", p.calls, p.last)
	}
	if r, ok := p.got.(post); !ok || r.Owner != "alice" {
		t.Fatalf("policy resource = %#v", p.got)
	}
	if az.calls != 0 {
		t.Fatalf("authorizer called %d times despite policy", az.calls)
	}

	// Non-owner denied by policy (still no RBAC fallback).
	if auth.Can(id, az, "update", post{Owner: "bob"}) {
		t.Fatal("non-owner should be denied by policy")
	}
	// Pointer resources resolve to the same policy (including pointer-to-pointer).
	if !auth.Can(id, az, "update", &post{Owner: "alice"}) {
		t.Fatal("pointer resource should resolve to policy")
	}
	pp := &post{Owner: "alice"}
	if !auth.Can(id, az, "update", &pp) {
		t.Fatal("pointer-to-pointer resource should resolve to policy")
	}
	// A matching policy can authorize even when no RBAC authorizer is wired.
	if !auth.Can(id, nil, "update", post{Owner: "alice"}) {
		t.Fatal("policy should decide even with nil authorizer")
	}

	// Replacing the policy takes effect; registering nil removes it and falls
	// back to RBAC.
	allowAll := &policyFunc{fn: func(*support.Identity, string, any) bool { return true }}
	auth.RegisterPolicy("Post", allowAll) // normalized to "post"
	if !auth.Can(id, az, "delete", post{Owner: "bob"}) {
		t.Fatal("replacement policy should allow")
	}
	if allowAll.calls != 1 {
		t.Fatalf("replacement policy calls = %d", allowAll.calls)
	}

	// A typed-nil Policy removes the registration (does not panic later).
	var nilPolicy *policyFunc
	auth.RegisterPolicy("post", nilPolicy)
	if auth.Can(id, az, "update", post{Owner: "bob"}) != true {
		t.Fatal("typed-nil policy should remove and fall back to RBAC")
	}
	if az.calls != 1 || len(az.lastReq) != 1 || az.lastReq[0] != "update" {
		t.Fatalf("RBAC fallback = calls %d req %v", az.calls, az.lastReq)
	}

	// Blank resource names are ignored and do not remove existing policies.
	auth.RegisterPolicy("post", allowAll)
	auth.RegisterPolicy("  ", nil)
	if !auth.Can(id, az, "delete", post{Owner: "bob"}) {
		t.Fatal("blank-name unregister must not remove the post policy")
	}
	if allowAll.calls != 2 {
		t.Fatalf("policy should still be registered: calls = %d", allowAll.calls)
	}

	// Generic type instantiations match their base type name.
	auth.RegisterPolicy("box", allowAll)
	t.Cleanup(func() { auth.RegisterPolicy("box", nil) })
	if !auth.Can(id, az, "read", box[int]{V: 1}) {
		t.Fatal("generic resource should match base-name policy")
	}

	auth.RegisterPolicy("post", nil)
}

func TestCan(t *testing.T) {
	p := &policyFunc{fn: func(id *support.Identity, action string, resource any) bool {
		return action == "view" && id.UserID == "u1"
	}}
	auth.RegisterPolicy("post", p)
	t.Cleanup(func() { auth.RegisterPolicy("post", nil) })
	az := &stubAuthorizer{result: true}

	// Nil identity is always denied and never reaches the policy.
	if auth.Can(nil, az, "view", post{Owner: "u1"}) {
		t.Fatal("nil identity must be denied")
	}
	if p.calls != 0 {
		t.Fatalf("policy called %d times for nil identity", p.calls)
	}

	// Policy decision true/false.
	if !auth.Can(&support.Identity{UserID: "u1"}, az, "view", post{}) {
		t.Fatal("policy should allow")
	}
	if auth.Can(&support.Identity{UserID: "u1"}, az, "edit", post{}) {
		t.Fatal("policy should deny")
	}
	if az.calls != 0 {
		t.Fatalf("authorizer called %d times; policy should take precedence", az.calls)
	}

	// No policy for the resource type + nil authorizer -> deny.
	if auth.Can(&support.Identity{UserID: "u1"}, nil, "view", struct{}{}) {
		t.Fatal("nil authorizer without policy must deny")
	}
	// A typed-nil authorizer behaves like nil (deny, no panic).
	var nilAZ *stubAuthorizer
	if auth.Can(&support.Identity{UserID: "u1"}, nilAZ, "view", struct{}{}) {
		t.Fatal("typed-nil authorizer must deny")
	}
	// A typed-nil resource has no type: RBAC fallback, policy not invoked.
	before := p.calls
	az2 := &stubAuthorizer{result: true}
	var nilPost *post
	if !auth.Can(&support.Identity{UserID: "u1"}, az2, "post:view", nilPost) {
		t.Fatal("typed-nil resource should fall back to RBAC")
	}
	if p.calls != before {
		t.Fatal("policy must not be invoked for typed-nil resource")
	}
	if az2.calls != 1 {
		t.Fatalf("typed-nil resource fallback calls = %d, want 1", az2.calls)
	}
	// Nil resource has no type -> RBAC fallback.
	if !auth.Can(&support.Identity{UserID: "u1"}, az, "post:view", nil) {
		t.Fatal("nil resource should fall back to RBAC authorizer")
	}
	if az.calls != 1 || az.lastReq[0] != "post:view" {
		t.Fatalf("fallback call = %d %v", az.calls, az.lastReq)
	}
}

type UserProfile struct{ Owner string }

func TestPolicyCanonicalResourceKeys(t *testing.T) {
	id := &support.Identity{UserID: "u1"}

	// Registration via snake_case must match a PascalCase Go type. A policy
	// denial must not silently fall back to an authorizer that would allow.
	deny := &policyFunc{fn: func(*support.Identity, string, any) bool { return false }}
	auth.RegisterPolicy("user_profile", deny)
	t.Cleanup(func() { auth.RegisterPolicy("userprofile", nil) })
	az := &stubAuthorizer{result: true}
	if auth.Can(id, az, "update", &UserProfile{Owner: "u1"}) {
		t.Fatal("registered policy must take precedence over authorizer fallback")
	}
	if deny.calls != 1 {
		t.Fatalf("policy calls = %d, want 1", deny.calls)
	}
	if az.calls != 0 {
		t.Fatalf("authorizer called %d times despite matching policy", az.calls)
	}

	// Duplicate registration under a different spelling replaces the same
	// canonical key instead of creating a second unreachable entry.
	allow := &policyFunc{fn: func(*support.Identity, string, any) bool { return true }}
	auth.RegisterPolicy("UserProfile", allow)
	if !auth.Can(id, az, "view", UserProfile{Owner: "someone-else"}) {
		t.Fatal("replacement policy for canonical key should allow")
	}
	if allow.calls != 1 || deny.calls != 1 || az.calls != 0 {
		t.Fatalf("replacement calls allow=%d deny=%d authorizer=%d", allow.calls, deny.calls, az.calls)
	}

	// Unregistering through another canonical spelling removes the policy and
	// restores RBAC fallback.
	auth.RegisterPolicy("user-profile", nil)
	if !auth.Can(id, az, "view", UserProfile{}) {
		t.Fatal("removed policy should fall back to authorizer")
	}
	if az.calls != 1 || len(az.lastReq) != 1 || az.lastReq[0] != "view" {
		t.Fatalf("authorizer fallback = calls %d req %v", az.calls, az.lastReq)
	}

	// Single-word keys remain lowercase and work with replacement/removal (the
	// existing post tests cover this too).
	postPolicy := &policyFunc{fn: func(*support.Identity, string, any) bool { return true }}
	auth.RegisterPolicy("Post", postPolicy)
	t.Cleanup(func() { auth.RegisterPolicy("post", nil) })
	if !auth.Can(id, nil, "read", post{}) || postPolicy.calls != 1 {
		t.Fatalf("single-word Post policy calls = %d", postPolicy.calls)
	}
}

type article struct{}

func TestFallbackRBAC(t *testing.T) {
	// No Policy is registered for article: Can must fall back to the
	// Authorizer with the action as the single required permission code.
	az := &stubAuthorizer{result: false}
	id := &support.Identity{UserID: "u1"}
	if auth.Can(id, az, "article:update", article{}) {
		t.Fatal("stub false should deny")
	}
	if az.calls != 1 || az.lastID != id || len(az.lastReq) != 1 || az.lastReq[0] != "article:update" {
		t.Fatalf("authorizer fallback = calls %d id %v req %v", az.calls, az.lastID, az.lastReq)
	}

	// Real RBACAuthorizer integration: permission codes decide.
	rbac := auth.NewRBACAuthorizer(nil, func(_ context.Context, i *support.Identity) ([]string, error) {
		if i.UserID == "admin" {
			return []string{"article:update"}, nil
		}
		return []string{"article:view"}, nil
	}, 0, 0)
	if !auth.Can(&support.Identity{UserID: "admin"}, rbac, "article:update", article{}) {
		t.Fatal("RBAC should allow admin with article:update")
	}
	if auth.Can(&support.Identity{UserID: "reader"}, rbac, "article:update", article{}) {
		t.Fatal("RBAC should deny missing permission")
	}
	if auth.Can(nil, rbac, "article:update", article{}) {
		t.Fatal("nil identity should be denied")
	}
}

func TestPolicyConcurrent(t *testing.T) {
	pol := allowPolicy{}
	auth.RegisterPolicy("concurrentpost", pol)
	t.Cleanup(func() { auth.RegisterPolicy("concurrentpost", nil) })
	id := &support.Identity{UserID: "u1"}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 100; j++ {
				if i%2 == 0 && j%10 == 0 {
					auth.RegisterPolicy("concurrentpost", pol)
				}
				if !auth.Can(id, nil, "view", concurrentPost{}) {
					t.Error("concurrent Can denied")
					return
				}
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}
