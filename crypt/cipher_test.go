package crypt

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func legacyCiphertext(t *testing.T, c *Cipher, version, plain string) string {
	t.Helper()
	raw, err := c.EncryptBytes([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	return version + ":" + base64.StdEncoding.EncodeToString(raw)
}

func TestKeyringMultiGenerationAndMetadata(t *testing.T) {
	k1, k2, k3 := testKey(t), testKey(t), testKey(t)
	c1, err := NewCipher(k1)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewCipherKeyring(k2, k1)
	if err != nil {
		t.Fatal(err)
	}
	c3, err := NewCipherKeyring(k3, k2, k1)
	if err != nil {
		t.Fatal(err)
	}
	if c3.KeyID() != keyIDFor(mustDecodeKey(t, k3)) || c3.KeyCount() != 3 {
		t.Fatalf("keyring current=%q count=%d", c3.KeyID(), c3.KeyCount())
	}
	wantIDs := []string{c3.KeyID(), c2.KeyID(), c1.KeyID()}
	if got := c3.KeyIDs(); strings.Join(got, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("KeyIDs = %v, want %v", got, wantIDs)
	}
	// Duplicate previous keys are de-duplicated.
	dup, err := NewCipherKeyring(k3, k2, k2, k1)
	if err != nil || dup.KeyCount() != 3 {
		t.Fatalf("duplicate keyring count=%d err=%v", dup.KeyCount(), err)
	}

	ct1, _ := c1.Encrypt("secret-1")
	ct2, _ := c2.Encrypt("secret-2")
	ct3, _ := c3.Encrypt("secret-3")
	for _, tc := range []struct {
		ct   string
		kid  string
		want string
	}{
		{ct1, c1.KeyID(), "secret-1"},
		{ct2, c2.KeyID(), "secret-2"},
		{ct3, c3.KeyID(), "secret-3"},
	} {
		version, kid, err := ParseCiphertextMetadata(tc.ct)
		if err != nil || version != "v3" || kid != tc.kid {
			t.Fatalf("metadata(%q) = %q,%q,%v", tc.ct, version, kid, err)
		}
		if !strings.HasPrefix(tc.ct, "v3:"+tc.kid+":") {
			t.Fatalf("ciphertext %q lacks v3 key id %q", tc.ct, tc.kid)
		}
		got, err := c3.Decrypt(tc.ct)
		if err != nil || got != tc.want {
			t.Fatalf("Decrypt(%q) = %q, %v; want %q", tc.ct, got, err, tc.want)
		}
	}

	// Environment multi-key list + legacy single previous key are merged.
	t.Setenv("AXON_APP_PREVIOUS_KEY", k2)
	t.Setenv("AXON_APP_PREVIOUS_KEYS", k1)
	envC, err := NewCipher(k3)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ct, want string }{{ct1, "secret-1"}, {ct2, "secret-2"}} {
		if got, err := envC.Decrypt(tc.ct); err != nil || got != tc.want {
			t.Fatalf("env keyring decrypt = %q, %v", got, err)
		}
	}
	cfgC, err := NewCipherFromConfig(k3, k2, []string{k1})
	if err != nil || cfgC.KeyCount() != 3 {
		t.Fatalf("NewCipherFromConfig count=%d err=%v", cfgC.KeyCount(), err)
	}
}

func TestLegacyV1V2CiphertextCompatibility(t *testing.T) {
	k1, k2, k3 := testKey(t), testKey(t), testKey(t)
	c1, _ := NewCipher(k1)
	c2, _ := NewCipher(k2)
	v1 := legacyCiphertext(t, c1, "v1", "legacy-one")
	v2 := legacyCiphertext(t, c2, "v2", "legacy-two")

	ring, err := NewCipherKeyring(k3, k2, k1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ct, want string }{
		{v1, "legacy-one"},
		{v2, "legacy-two"},
		{strings.TrimPrefix(legacyCiphertext(t, c1, "v1", "legacy-no-prefix"), "v1:"), "legacy-no-prefix"},
	} {
		got, err := ring.Decrypt(tc.ct)
		if err != nil || got != tc.want {
			t.Fatalf("legacy Decrypt(%q) = %q, %v; want %q", tc.ct, got, err, tc.want)
		}
	}

	// Encrypted GORM field can read legacy v1/v2 ciphertexts too.
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	SetDefault(ring)
	for _, ct := range []string{v1, v2} {
		var e Encrypted
		if err := e.Scan(ct); err != nil {
			t.Fatalf("Encrypted.Scan legacy %q: %v", ct, err)
		}
		if e.String() == "" {
			t.Fatalf("Encrypted.Scan legacy %q returned empty", ct)
		}
	}
}

func TestKeyringMissingKeyAndExplicitErrors(t *testing.T) {
	k1, k2 := testKey(t), testKey(t)
	c1, _ := NewCipher(k1)
	ct, _ := c1.Encrypt("needs-old-key")
	if _, err := c1.Decrypt("v3:" + "deadbeefdeadbeef" + ":AAAA"); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("unknown key id err = %v, want ErrMissingKey", err)
	}
	c2, _ := NewCipher(k2)
	if _, err := c2.Decrypt(ct); !errors.Is(err, ErrMissingKey) || !strings.Contains(err.Error(), c1.KeyID()) {
		t.Fatalf("missing current key err = %v, want ErrMissingKey naming %q", err, c1.KeyID())
	}
	legacy := legacyCiphertext(t, c1, "v1", "old-legacy")
	if _, err := c2.Decrypt(legacy); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("missing legacy key err = %v, want ErrMissingKey", err)
	}
	if _, err := c1.Decrypt("v9:abc"); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("unknown version err = %v, want ErrUnknownVersion", err)
	}
	if _, err := c1.Decrypt("v3:onlykid"); err == nil {
		t.Fatal("malformed v3 metadata should error")
	}
	if _, err := NewCipherKeyring(k2, "not-base64"); err == nil || !strings.Contains(err.Error(), "previous key") {
		t.Fatalf("invalid previous key err = %v", err)
	}
	ring, err := NewCipherKeyring(k2, "", "  ")
	if err != nil || ring.KeyCount() != 1 {
		t.Fatalf("empty previous keys should be ignored: count=%d err=%v", ring.KeyCount(), err)
	}
	if _, err := ring.DecryptBytes([]byte("not-a-valid-gcm-blob")); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("DecryptBytes missing key err = %v", err)
	}
}

func TestNeedsReencryptAndHMACKeyring(t *testing.T) {
	k1, k2 := testKey(t), testKey(t)
	c1, _ := NewCipher(k1)
	c2, _ := NewCipherKeyring(k2, k1)
	oldCT, _ := c1.Encrypt("old")
	newCT, _ := c2.Encrypt("new")
	if need, err := c2.NeedsReencrypt(oldCT); err != nil || !need {
		t.Fatalf("old NeedsReencrypt = %v, %v; want true", need, err)
	}
	if need, err := c2.NeedsReencrypt(newCT); err != nil || need {
		t.Fatalf("current NeedsReencrypt = %v, %v; want false", need, err)
	}
	legacy := legacyCiphertext(t, c2, "v1", "legacy")
	if need, err := c2.NeedsReencrypt(legacy); err != nil || !need {
		t.Fatalf("legacy NeedsReencrypt = %v, %v; want true", need, err)
	}
	if _, err := c2.NeedsReencrypt("v9:abc"); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("NeedsReencrypt unknown version err = %v", err)
	}

	sigOld := c1.HMAC("payload")
	if !c2.VerifyHMAC("payload", sigOld) {
		t.Fatal("keyring did not verify HMAC from previous key")
	}
	rawOld, _ := base64.StdEncoding.DecodeString(sigOld)
	if !c2.VerifyHMACBytes("payload", rawOld) {
		t.Fatal("keyring did not verify raw HMAC from previous key")
	}
	if c2.VerifyHMAC("changed", sigOld) {
		t.Fatal("HMAC verified for modified payload")
	}
	sigNew := c2.HMAC("payload")
	if sigNew == sigOld || !c2.VerifyHMAC("payload", sigNew) {
		t.Fatalf("current HMAC behaviour broken: old=%q new=%q", sigOld, sigNew)
	}
	if bytes.Equal(rawOld, []byte("")) {
		t.Fatal("HMAC unexpectedly empty")
	}
}

func TestEncryptedScanUsesKeyIDRegistryAndContextCipher(t *testing.T) {
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	SetDefault(nil)

	k1, k2 := testKey(t), testKey(t)
	c1, err := NewCipher(k1)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c1.Encrypt("scoped-secret")
	if err != nil {
		t.Fatal(err)
	}
	// v3 metadata resolves the exact registered key without the global default.
	var e Encrypted
	if err := e.Scan(ct); err != nil || e.String() != "scoped-secret" {
		t.Fatalf("Encrypted.Scan registered key id = %q, %v", e.String(), err)
	}
	var unknown Encrypted
	if err := unknown.Scan("v3:deadbeefdeadbeef:AAAA"); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("unknown key id scan err = %v, want ErrMissingKey", err)
	}

	c2, _ := NewCipher(k2)
	legacy := legacyCiphertext(t, c2, "v1", "legacy-requires-default")
	var legacyEnc Encrypted
	if err := legacyEnc.Scan(legacy); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("legacy scan without default err = %v, want ErrMissingKey", err)
	}

	expr := NewEncrypted("via-context").GormValue(WithCipher(context.Background(), c2), nil)
	if len(expr.Vars) != 1 {
		t.Fatalf("GormValue vars = %#v", expr.Vars)
	}
	got, ok := expr.Vars[0].(string)
	if !ok || !strings.HasPrefix(got, "v3:"+c2.KeyID()+":") {
		t.Fatalf("GormValue ciphertext = %#v, want v3 key id %q", expr.Vars[0], c2.KeyID())
	}
	if _, err := c2.Decrypt(got); err != nil {
		t.Fatalf("GormValue ciphertext did not decrypt: %v", err)
	}
	// No context and no default produces an explicit driver error value rather
	// than silently storing plaintext.
	errExpr := NewEncrypted("no-cipher").GormValue(context.Background(), nil)
	if len(errExpr.Vars) != 1 {
		t.Fatalf("error GormValue vars = %#v", errExpr.Vars)
	}
	valuer, ok := errExpr.Vars[0].(driver.Valuer)
	if !ok {
		t.Fatalf("error GormValue var type = %T, want driver.Valuer", errExpr.Vars[0])
	}
	if _, err := valuer.Value(); err == nil || !strings.Contains(err.Error(), "no cipher configured") {
		t.Fatalf("error GormValue driver error = %v", err)
	}
}

func mustDecodeKey(t *testing.T, encoded string) []byte {
	t.Helper()
	key, err := decodeKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
