package auth_test

import (
	"testing"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/support"
)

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
