package auth_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

type failingAuthCache struct {
	cache.CacheInterface
	failReads  atomic.Bool
	failDelete atomic.Bool
}

func (c *failingAuthCache) Get(ctx context.Context, key string) (any, bool) {
	if c.failReads.Load() {
		return nil, false
	}
	return c.CacheInterface.Get(ctx, key)
}

func (c *failingAuthCache) GetAndDelete(ctx context.Context, key string) (any, bool) {
	if c.failReads.Load() {
		return nil, false
	}
	return c.CacheInterface.GetAndDelete(ctx, key)
}

func (c *failingAuthCache) Has(ctx context.Context, key string) bool {
	if c.failReads.Load() {
		return false
	}
	return c.CacheInterface.Has(ctx, key)
}

func (c *failingAuthCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.failReads.Load() {
		return nil, false, errors.New("auth cache unavailable")
	}
	return cache.GetChecked(ctx, c.CacheInterface, key)
}

func (c *failingAuthCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	if c.failReads.Load() {
		return nil, false, errors.New("auth cache unavailable")
	}
	return cache.GetAndDeleteChecked(ctx, c.CacheInterface, key)
}

func (c *failingAuthCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if c.failReads.Load() {
		return false, errors.New("auth cache unavailable")
	}
	return cache.HasChecked(ctx, c.CacheInterface, key)
}

func (c *failingAuthCache) DeleteByPrefix(ctx context.Context, prefix string) error {
	if c.failDelete.Load() {
		return errors.New("auth cache delete unavailable")
	}
	return c.CacheInterface.DeleteByPrefix(ctx, prefix)
}

func TestShorthandSecretUsesConfiguredDefaultGuard(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	reg, err := auth.NewGuardRegistry(config.JWTConfig{
		Default: "api",
		Secret:  "0123456789abcdef0123456789abcdef",
	}, c)
	if err != nil {
		t.Fatalf("NewGuardRegistry: %v", err)
	}
	names := reg.Names()
	if len(names) != 1 || names[0] != "api" {
		t.Fatalf("guards = %v, want [api]", names)
	}
	if reg.Get("") == nil || reg.Get("api") == nil {
		t.Fatal("default guard not resolvable")
	}
}

func TestRefreshWrongGuardDoesNotAffectFamilies(t *testing.T) {
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg := func(secret, issuer string) config.JWTGuardConfig {
		return config.JWTGuardConfig{
			Secret: secret, Algo: "HS256", Issuer: issuer, Audience: "app",
			TTL: "2h", RefreshTTL: "720h",
		}
	}
	api, err := auth.NewJWTManager("api", cfg("0123456789abcdef0123456789abcdef", "axon-api"), c)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := auth.NewJWTManager("admin", cfg("fedcba9876543210fedcba9876543210", "axon-admin"), c)
	if err != nil {
		t.Fatal(err)
	}
	_, apiRefresh, err := api.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, adminRefresh, err := admin.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.Refresh(apiRefresh); err == nil {
		t.Fatal("wrong guard accepted api refresh token")
	}
	_, apiNext, err := api.Refresh(apiRefresh)
	if err != nil {
		t.Fatalf("wrong guard attempt disturbed api family: %v", err)
	}
	if _, _, err := api.Refresh(apiRefresh); err == nil {
		t.Fatal("replayed api refresh should fail")
	}
	if _, _, err := api.Refresh(apiNext); err == nil {
		t.Fatal("api family successor should be revoked")
	}
	if _, _, err := admin.Refresh(adminRefresh); err != nil {
		t.Fatalf("admin family should not be affected by api reuse detection: %v", err)
	}
}

func TestRefreshCacheErrorDoesNotRevokeFamily(t *testing.T) {
	fc := &failingAuthCache{CacheInterface: newCache(t)}
	m := newJWT(t, fc)
	_, r1, err := m.Sign(&support.Identity{UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	_, r2, err := m.Refresh(r1)
	if err != nil {
		t.Fatalf("initial Refresh: %v", err)
	}

	fc.failReads.Store(true)
	if _, _, err := m.Refresh(r2); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("Refresh during cache outage = %v, want unavailable error", err)
	}

	// The family must remain usable after the outage (a transient read error
	// must not be treated as token replay / family revocation).
	fc.failReads.Store(false)
	_, r3, err := m.Refresh(r2)
	if err != nil {
		t.Fatalf("family was revoked by cache outage: %v", err)
	}

	// A genuine miss still triggers replay detection and revokes the family.
	if _, _, err := m.Refresh(r2); err == nil || !strings.Contains(err.Error(), "reuse") {
		t.Fatalf("true replay error = %v, want reuse detection", err)
	}
	if _, _, err := m.Refresh(r3); err == nil {
		t.Fatal("true replay must revoke the family successor")
	}
}

func TestRevokeAllAndInvalidateUserPropagateCacheErrors(t *testing.T) {
	fc := &failingAuthCache{CacheInterface: newCache(t)}
	m := newJWT(t, fc)
	fc.failDelete.Store(true)
	if err := m.RevokeAll("u1"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("RevokeAll error = %v, want cache error", err)
	}
	a := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	if err := a.InvalidateUser("", "u1"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("InvalidateUser error = %v, want cache error", err)
	}
}

func TestProviderTimeoutDoesNotPoisonPermissionCache(t *testing.T) {
	c := newCache(t)
	var calls atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	a := auth.NewRBACAuthorizer(c, func(context.Context, *support.Identity) ([]string, error) {
		calls.Add(1)
		if fail.Load() {
			return nil, errors.New("transient provider failure")
		}
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	id := &support.Identity{UserID: "u1"}
	if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); ok || !errors.Is(err, auth.ErrAuthorizerUnavailable) {
		t.Fatalf("failed check = %v, %v; want false + ErrAuthorizerUnavailable", ok, err)
	}
	fail.Store(false)
	for i := 0; i < 2; i++ {
		if ok, err := a.CheckContext(context.Background(), id, []string{"user:read"}); err != nil || !ok {
			t.Fatalf("recovered check %d = %v, %v; want true,nil", i, ok, err)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("provider calls = %d, want 2 (failure not cached, success cached)", got)
	}
}

func TestPermissionCacheReadFailureFallsBackToProvider(t *testing.T) {
	fc := &failingAuthCache{CacheInterface: newCache(t)}
	var providerCalls atomic.Int32
	a := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		providerCalls.Add(1)
		return []string{"user:read"}, nil
	}, 0, time.Minute)
	fc.failReads.Store(true)
	if !a.Check(&support.Identity{UserID: "u1"}, []string{"user:read"}) {
		t.Fatal("cache read failure should fall back to the permission provider")
	}
	if providerCalls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1", providerCalls.Load())
	}

	// Provider errors still deny even when the cache is failing.
	var errorCalls atomic.Int32
	b := auth.NewRBACAuthorizer(fc, func(context.Context, *support.Identity) ([]string, error) {
		errorCalls.Add(1)
		return nil, errors.New("provider unavailable")
	}, 0, time.Minute)
	if b.Check(&support.Identity{UserID: "u2"}, []string{"user:read"}) {
		t.Fatal("provider error must deny")
	}
	if errorCalls.Load() != 1 {
		t.Fatalf("error provider calls = %d, want 1", errorCalls.Load())
	}
}
