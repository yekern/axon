package auth_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

func newCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	return c
}

func newJWT(t *testing.T, c cache.CacheInterface) *auth.JWTManager {
	t.Helper()
	m, err := auth.NewJWTManager("test", config.JWTGuardConfig{
		Secret:     "0123456789abcdef0123456789abcdef",
		Algo:       "HS256",
		Issuer:     "axon",
		Audience:   "app",
		TTL:        "2h",
		RefreshTTL: "720h",
	}, c)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}
	return m
}

func newJWTWith(t *testing.T, c cache.CacheInterface, secret, algo, issuer string) *auth.JWTManager {
	t.Helper()
	m, err := auth.NewJWTManager("test", config.JWTGuardConfig{
		Secret:     secret,
		Algo:       algo,
		Issuer:     issuer,
		Audience:   "app",
		TTL:        "2h",
		RefreshTTL: "720h",
	}, c)
	if err != nil {
		t.Fatalf("jwt: %v", err)
	}
	return m
}

func TestJWT(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)

	id := &support.Identity{UserID: "u1", TenantID: "t1", Roles: []string{"user"}}
	access, refresh, err := m.Sign(id)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if access == "" || refresh == "" {
		t.Fatal("empty tokens")
	}

	got, err := m.Parse(access)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.UserID != "u1" || got.TenantID != "t1" || len(got.Roles) != 1 || got.Roles[0] != "user" {
		t.Fatalf("identity = %+v", got)
	}

	// type confusion: refresh is not a valid access token, and vice versa
	if _, err := m.Parse(refresh); err == nil {
		t.Fatal("refresh token should not parse as access")
	}
	if _, _, err := m.Refresh(access); err == nil {
		t.Fatal("access token should not refresh")
	}

	// wrong secret
	wrong := newJWTWith(t, c, "fedcba9876543210fedcba9876543210", "HS256", "axon")
	if _, err := wrong.Parse(access); err == nil {
		t.Fatal("wrong secret should fail parse")
	}
	// wrong algo
	h384 := newJWTWith(t, c, "0123456789abcdef0123456789abcdef", "HS384", "axon")
	if _, err := h384.Parse(access); err == nil {
		t.Fatal("wrong algo should fail parse")
	}
	// wrong issuer
	wrongIss := newJWTWith(t, c, "0123456789abcdef0123456789abcdef", "HS256", "other")
	if _, err := wrongIss.Parse(access); err == nil {
		t.Fatal("wrong issuer should fail parse")
	}
}

func TestRefresh(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, refresh, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}

	access, newRefresh, err := m.Refresh(refresh)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if newRefresh == "" || newRefresh == refresh {
		t.Fatal("refresh should rotate to a new token")
	}
	got, err := m.Parse(access)
	if err != nil || got.UserID != "u1" {
		t.Fatalf("refreshed identity = %+v, %v", got, err)
	}
	// old refresh is single-use after rotation
	if _, _, err := m.Refresh(refresh); err == nil {
		t.Fatal("old refresh should be consumed after rotation")
	}
}

func TestRefreshReuseRevokesFamily(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, r1, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, r2, err := m.Refresh(r1)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	// Replaying the consumed refresh token must detect reuse and revoke the
	// successor in the same family.
	if _, _, err := m.Refresh(r1); err == nil || !strings.Contains(err.Error(), "reuse") {
		t.Fatalf("replayed refresh error = %v, want reuse detection", err)
	}
	if _, _, err := m.Refresh(r2); err == nil {
		t.Fatal("family successor should be revoked after reuse detection")
	}
	// A fresh login creates a new family and is unaffected by the old family.
	_, r3, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Refresh(r3); err != nil {
		t.Fatalf("new family should work after family revocation: %v", err)
	}
}

func TestRefreshReuseOnlyRevokesSameFamily(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, rA, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, rB, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, rA2, err := m.Refresh(rA)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Refresh(rA); err == nil {
		t.Fatal("replayed rA should fail")
	}
	if _, _, err := m.Refresh(rA2); err == nil {
		t.Fatal("family A successor should be revoked")
	}
	if _, _, err := m.Refresh(rB); err != nil {
		t.Fatalf("unrelated family B should survive: %v", err)
	}
}

func TestRevokeOnlyRemovesFamily(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, rA, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, rB, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Revoke(rA); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, _, err := m.Refresh(rA); err == nil {
		t.Fatal("revoked family token should fail")
	}
	if _, _, err := m.Refresh(rB); err != nil {
		t.Fatalf("other family should survive Revoke: %v", err)
	}
}

type setFailCache struct {
	cache.CacheInterface
	fail atomic.Bool
}

func (c *setFailCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.fail.Load() {
		return errors.New("set failed")
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func TestRefreshStoreFailureDoesNotIssueTokens(t *testing.T) {
	fc := &setFailCache{CacheInterface: newCache(t)}
	m := newJWT(t, fc)
	_, refresh, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	fc.fail.Store(true)
	access, nextRefresh, err := m.Refresh(refresh)
	if err == nil {
		t.Fatal("Refresh should fail when storing the rotated token fails")
	}
	if access != "" || nextRefresh != "" {
		t.Fatalf("failed Refresh leaked tokens: access=%q refresh=%q", access, nextRefresh)
	}
}

func TestConcurrentSignRefreshRevokeAll(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	tokens := make([]string, 0, 12)
	for range 12 {
		_, r, err := m.Sign(&support.Identity{UserID: "u1"})
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, r)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, 32)
	wg.Add(3)
	go func() {
		defer wg.Done()
		<-start
		for range 12 {
			if _, _, err := m.Sign(&support.Identity{UserID: "u1"}); err != nil {
				errCh <- err
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for _, r := range tokens {
			_, _, _ = m.Refresh(r) // revocation/reuse errors are expected
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 8 {
			if err := m.RevokeAll("u1"); err != nil {
				errCh <- err
			}
		}
	}()
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("unexpected concurrent error: %v", err)
	}
}

func TestRevoke(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, refresh, _ := m.Sign(&support.Identity{UserID: "u1"})

	if err := m.Revoke(refresh); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, _, err := m.Refresh(refresh); err == nil {
		t.Fatal("revoked refresh should fail")
	}
}

func TestRevokeAll(t *testing.T) {
	c := newCache(t)
	m := newJWT(t, c)
	_, r1, _ := m.Sign(&support.Identity{UserID: "u1"})
	_, r2, _ := m.Sign(&support.Identity{UserID: "u1"})
	_, rOther, _ := m.Sign(&support.Identity{UserID: "u2"})

	if err := m.RevokeAll("u1"); err != nil {
		t.Fatalf("RevokeAll: %v", err)
	}
	if _, _, err := m.Refresh(r1); err == nil {
		t.Fatal("r1 should be revoked")
	}
	if _, _, err := m.Refresh(r2); err == nil {
		t.Fatal("r2 should be revoked")
	}
	if _, _, err := m.Refresh(rOther); err != nil {
		t.Fatalf("u2 refresh should survive: %v", err)
	}
}

func TestRBAC(t *testing.T) {
	a := auth.NewRBACAuthorizer(newCache(t), func(ctx context.Context, id *support.Identity) ([]string, error) {
		return []string{"a:read", "b:write", "c:delete"}, nil
	}, 0, time.Minute)
	id := &support.Identity{UserID: "u1"}

	if !a.Check(id, []string{"a:read", "b:write"}) {
		t.Fatal("all-of should pass")
	}
	if a.Check(id, []string{"a:read", "b:read"}) {
		t.Fatal("missing b:read should fail")
	}
	if a.Check(nil, []string{"a:read"}) {
		t.Fatal("nil identity should fail")
	}
}

func TestAnyOf(t *testing.T) {
	a := auth.NewRBACAuthorizer(newCache(t), func(ctx context.Context, id *support.Identity) ([]string, error) {
		return []string{"a:read", "b:write"}, nil
	}, 0, time.Minute)
	id := &support.Identity{UserID: "u1"}

	if !a.Check(id, []string{"a:read|c:delete"}) {
		t.Fatal("any-of should match a:read")
	}
	if !a.Check(id, []string{"x:read|b:write"}) {
		t.Fatal("any-of should match b:write")
	}
	if a.Check(id, []string{"x:read|y:write"}) {
		t.Fatal("any-of should fail when neither matches")
	}
}

func TestSuperAdmin(t *testing.T) {
	a := auth.NewRBACAuthorizer(newCache(t), func(ctx context.Context, id *support.Identity) ([]string, error) {
		return []string{"*"}, nil
	}, 0, time.Minute)

	if !a.Check(&support.Identity{UserID: "u1"}, []string{"anything:read", "other:write"}) {
		t.Fatal("super admin should short-circuit")
	}
}

func TestTenant(t *testing.T) {
	a := auth.NewRBACAuthorizer(newCache(t), func(ctx context.Context, id *support.Identity) ([]string, error) {
		if id.TenantID == "t1" {
			return []string{"a:read"}, nil
		}
		if id.TenantID == "t2" {
			return []string{"b:read"}, nil
		}
		return nil, nil
	}, 0, time.Minute)

	if !a.Check(&support.Identity{UserID: "u1", TenantID: "t1"}, []string{"a:read"}) {
		t.Fatal("t1 should have a:read")
	}
	if a.Check(&support.Identity{UserID: "u1", TenantID: "t1"}, []string{"b:read"}) {
		t.Fatal("t1 should not have b:read")
	}
	if !a.Check(&support.Identity{UserID: "u1", TenantID: "t2"}, []string{"b:read"}) {
		t.Fatal("t2 should have b:read")
	}
	if a.Check(&support.Identity{UserID: "u1", TenantID: "t2"}, []string{"a:read"}) {
		t.Fatal("t2 should not have a:read")
	}
}
func TestGuardRegistry(t *testing.T) {
	c := newCache(t)
	g, err := auth.NewGuardRegistry(config.JWTConfig{
		Default: "api",
		Guards: map[string]config.JWTGuardConfig{
			"api":   {Secret: "0123456789abcdef0123456789abcdef", Algo: "HS256", Issuer: "axon", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
			"admin": {Secret: "fedcba9876543210fedcba9876543210", Algo: "HS256", Issuer: "axon-admin", Audience: "app", TTL: "2h", RefreshTTL: "720h"},
		},
	}, c)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}

	if got := g.Names(); len(got) != 2 {
		t.Fatalf("Names = %v", got)
	}
	if g.Default() != g.Get("api") {
		t.Fatal("Default should be api")
	}

	// cross-guard isolation: an admin-signed token must not parse with api
	adminTok, _, _ := g.Get("admin").Sign(&support.Identity{UserID: "a1"})
	if _, err := g.Get("api").Parse(adminTok); err == nil {
		t.Fatal("admin token should not parse with api guard")
	}
	apiTok, _, _ := g.Get("api").Sign(&support.Identity{UserID: "u1"})
	if id, err := g.Get("api").Parse(apiTok); err != nil || id.UserID != "u1" {
		t.Fatalf("api roundtrip = %+v, %v", id, err)
	}

	// missing default guard → error
	if _, err := auth.NewGuardRegistry(config.JWTConfig{
		Default: "nope",
		Guards:  map[string]config.JWTGuardConfig{"api": {Secret: "0123456789abcdef0123456789abcdef"}},
	}, c); err == nil {
		t.Fatal("missing default guard should error")
	}
	// no guards → error
	if _, err := auth.NewGuardRegistry(config.JWTConfig{}, c); err == nil {
		t.Fatal("empty guards should error")
	}
}

func TestRBACGuardIsolation(t *testing.T) {
	a := auth.NewRBACAuthorizer(newCache(t), func(_ context.Context, id *support.Identity) ([]string, error) {
		if id.Guard == "admin" {
			return []string{"*"}, nil
		}
		return []string{"read"}, nil
	}, 0, time.Minute)

	admin := &support.Identity{UserID: "1", Guard: "admin"}
	api := &support.Identity{UserID: "1", Guard: "api"}
	if !a.Check(admin, []string{"anything"}) {
		t.Fatal("admin should be super user")
	}
	// Same numeric user ID under another guard must not inherit admin's cached *
	if a.Check(api, []string{"write"}) {
		t.Fatal("api guard inherited admin's cached permissions")
	}
	if !a.Check(api, []string{"read"}) {
		t.Fatal("api guard should keep its own permissions")
	}
	if err := a.InvalidateUser("", "1"); err != nil {
		t.Fatalf("InvalidateUser: %v", err)
	}
	if !a.Check(api, []string{"read"}) {
		t.Fatal("api permissions lost after invalidation")
	}
}

func TestGuardSecretShorthand(t *testing.T) {
	g, err := auth.NewGuardRegistry(config.JWTConfig{
		Secret: "0123456789abcdef0123456789abcdef",
	}, newCache(t))
	if err != nil {
		t.Fatalf("shorthand registry: %v", err)
	}
	if len(g.Names()) != 1 || g.Names()[0] != "default" {
		t.Fatalf("guards = %v, want [default]", g.Names())
	}
}
