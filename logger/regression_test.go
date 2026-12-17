package logger

import (
	"strings"
	"testing"
)

func TestMaskBoundariesAndCredentialKeys(t *testing.T) {
	if out := Mask("design=blue&assign=team-a"); out != "design=blue&assign=team-a" {
		t.Fatalf("non-sensitive keys were masked: %q", out)
	}
	if out := Mask("id=1834567890123456789"); strings.Contains(out, "*") {
		t.Fatalf("snowflake ID was corrupted: %q", out)
	}
	out := Mask("access_key=AKSECRET&secret_key=SKSECRET&api-key=K1")
	for _, secret := range []string{"AKSECRET", "SKSECRET", "K1"} {
		if strings.Contains(out, secret) {
			t.Fatalf("Mask leaked %q in %q", secret, out)
		}
	}
	if got := Mask("Authorization: Bearer top-secret"); strings.Contains(got, "top-secret") || !strings.Contains(got, "Authorization: ***") {
		t.Fatalf("header mask = %q", got)
	}
	if got := Mask("call 13800138000 now"); !strings.Contains(got, "138****8000") {
		t.Fatalf("phone mask = %q", got)
	}
	if got := Mask("phone=13800138000"); strings.Contains(got, "13800138000") {
		t.Fatalf("phone key value not masked: %q", got)
	}
	for _, raw := range []string{
		"client_secret=TOP_SECRET",
		"auth_token=TOP_SECRET",
		"session_token=TOP_SECRET",
		"user_password='TOP_SECRET'",
		"X-Auth-Token: TOP_SECRET",
	} {
		if out := Mask(raw); strings.Contains(out, "TOP_SECRET") {
			t.Fatalf("compound credential not masked: %q -> %q", raw, out)
		}
	}
}
