package config_test

import (
	"testing"

	"github.com/yekern/axon/config"
)

func TestCORSDefaultsIncludePatch(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, m := range cfg.Cors.AllowedMethods {
		if m == "PATCH" {
			return
		}
	}
	t.Fatalf("default cors.allowed_methods missing PATCH: %v", cfg.Cors.AllowedMethods)
}

func TestEnvJWTSecretShorthand(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	t.Setenv("AXON_JWT_SECRET", secret)
	t.Setenv("AXON_JWT_DEFAULT", "api")
	cfg, err := config.Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.JWT.Secret != secret || cfg.JWT.Default != "api" {
		t.Fatalf("jwt config = %+v, want secret/default from env", cfg.JWT)
	}
}
