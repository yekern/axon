package auth_test

import (
	"testing"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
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
