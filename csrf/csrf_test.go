package csrf

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestPass(t *testing.T) {
	c := &CSRF{}
	seen := map[string]bool{}
	for i := 0; i < 5; i++ {
		tok := c.Token()
		if len(tok) != 64 {
			t.Fatalf("token length = %d, want 64 hex chars", len(tok))
		}
		if _, err := hex.DecodeString(tok); err != nil {
			t.Fatalf("token %q is not hex: %v", tok, err)
		}
		if seen[tok] {
			t.Fatalf("duplicate token generated: %q", tok)
		}
		seen[tok] = true
		if !c.Verify(tok, tok) {
			t.Fatalf("Verify(%q, %q) = false, want true", tok, tok)
		}
	}
}

func TestReject(t *testing.T) {
	c := &CSRF{}
	tok := c.Token()
	other := c.Token()

	// Mutate one character (case changes are ineffective for digit-only hex).
	diff := tok[:len(tok)-1] + "0"
	if diff == tok {
		diff = tok[:len(tok)-1] + "1"
	}

	cases := []struct {
		name     string
		stored   string
		provided string
	}{
		{"both empty", "", ""},
		{"empty stored", "", tok},
		{"empty provided", tok, ""},
		{"truncated", tok[:len(tok)-1], tok},
		{"longer", tok, tok + "0"},
		{"mutated", tok, diff},
		{"different token", tok, other},
		{"uppercased", strings.ToLower(tok), strings.ToUpper(tok)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if c.Verify(tc.stored, tc.provided) {
				t.Fatalf("Verify(%q, %q) = true, want false", tc.stored, tc.provided)
			}
		})
	}
}

func TestSafeMethods(t *testing.T) {
	safe := []string{"GET", "HEAD", "OPTIONS", "TRACE"}
	for _, m := range safe {
		if !SafeMethod(m, safe) {
			t.Errorf("SafeMethod(%q) = false, want true", m)
		}
	}
	if !SafeMethod(" get ", safe) {
		t.Error("SafeMethod should be case/space-insensitive")
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "", "getx"} {
		if SafeMethod(m, safe) {
			t.Errorf("SafeMethod(%q) = true, want false", m)
		}
	}
	if SafeMethod("GET", nil) {
		t.Error("empty safe list should exempt nothing")
	}
	if !SafeMethod("CUSTOM", []string{"custom"}) {
		t.Error("custom safe method should match case-insensitively")
	}
}
