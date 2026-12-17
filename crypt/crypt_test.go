package crypt

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func testKey(t *testing.T) string {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return base64.StdEncoding.EncodeToString(key)
}

func TestCipher(t *testing.T) {
	c, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	ct, err := c.Encrypt("hello 世界")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !strings.HasPrefix(ct, "v1:") {
		t.Fatalf("ciphertext missing version prefix: %q", ct)
	}
	// two encryptions differ (random nonce)
	ct2, _ := c.Encrypt("hello 世界")
	if ct == ct2 {
		t.Fatal("nonce not randomized")
	}
	plain, err := c.Decrypt(ct)
	if err != nil || plain != "hello 世界" {
		t.Fatalf("Decrypt = %q, %v", plain, err)
	}
}

func TestHash(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	h, err := c.Hash("password")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if !strings.HasPrefix(h, "argon2id$m=65536,t=3,p=4$") {
		t.Fatalf("hash format = %q", h)
	}
}

func TestVerifyHash(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	h, _ := c.Hash("password")
	if !c.VerifyHash("password", h) {
		t.Fatal("correct password rejected")
	}
	if c.VerifyHash("wrong", h) {
		t.Fatal("wrong password accepted")
	}
}

func TestRandom(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	a, err := c.Random(16)
	if err != nil || a == "" {
		t.Fatalf("Random: %q, %v", a, err)
	}
	b, _ := c.Random(16)
	if a == b {
		t.Fatal("random tokens collided")
	}
}

func TestRotation(t *testing.T) {
	oldKey := testKey(t)
	// pre-rotation cipher encrypts with v1
	old, _ := NewCipher(oldKey)
	oldCT, _ := old.Encrypt("before rotation")
	if !strings.HasPrefix(oldCT, "v1:") {
		t.Fatalf("old ciphertext = %q", oldCT)
	}

	// rotation: new key becomes current, old key injected as previous
	t.Setenv("AXON_APP_PREVIOUS_KEY", oldKey)
	c, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatalf("NewCipher(rotated): %v", err)
	}

	// new ciphertext uses v2
	newCT, _ := c.Encrypt("after rotation")
	if !strings.HasPrefix(newCT, "v2:") {
		t.Fatalf("new ciphertext = %q", newCT)
	}
	// old ciphertext (v1) still decrypts via the previous key
	oldPlain, err := c.Decrypt(oldCT)
	if err != nil || oldPlain != "before rotation" {
		t.Fatalf("old decrypt = %q, %v", oldPlain, err)
	}
	// new ciphertext decrypts via the current key
	newPlain, err := c.Decrypt(newCT)
	if err != nil || newPlain != "after rotation" {
		t.Fatalf("new decrypt = %q, %v", newPlain, err)
	}
}

func TestMissingKey(t *testing.T) {
	if _, err := NewCipher(""); err == nil {
		t.Fatal("empty key should fail")
	}
	if _, err := NewCipher(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short key should fail")
	}
}

func TestEncrypted(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	SetDefault(c)
	t.Cleanup(func() { SetDefault(nil) })

	type secret struct {
		ID     uint `gorm:"primaryKey"`
		Secret Encrypted
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm: %v", err)
	}
	if err := db.AutoMigrate(&secret{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Create(&secret{Secret: NewEncrypted("hunter2")}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}

	// the column holds ciphertext
	var raw struct{ Secret string }
	if err := db.Raw("SELECT secret FROM secrets").Scan(&raw).Error; err != nil {
		t.Fatalf("raw: %v", err)
	}
	if !strings.HasPrefix(raw.Secret, "v1:") {
		t.Fatalf("column not encrypted: %q", raw.Secret)
	}

	// reading decrypts transparently
	var got secret
	if err := db.First(&got, 1).Error; err != nil {
		t.Fatalf("first: %v", err)
	}
	if got.Secret.String() != "hunter2" {
		t.Fatalf("decrypted = %q, want hunter2", got.Secret.String())
	}
}

func TestDecryptAcrossSecondRotation(t *testing.T) {
	k1, k2, k3 := testKey(t), testKey(t), testKey(t)
	// First rotation: K2 current, K1 previous, writes v2.
	t.Setenv("AXON_APP_PREVIOUS_KEY", k1)
	c2, err := NewCipher(k2)
	if err != nil {
		t.Fatal(err)
	}
	v2FromK2, err := c2.Encrypt("from-k2")
	if err != nil || !strings.HasPrefix(v2FromK2, "v2:") {
		t.Fatalf("v2FromK2 = %q, %v", v2FromK2, err)
	}
	// Previous key removed; K2 keeps writing v1.
	t.Setenv("AXON_APP_PREVIOUS_KEY", "")
	c2Only, _ := NewCipher(k2)
	v1FromK2, _ := c2Only.Encrypt("also-k2")
	if !strings.HasPrefix(v1FromK2, "v1:") {
		t.Fatalf("v1FromK2 = %q", v1FromK2)
	}
	// Second rotation: K3 current, K2 previous. Both K2 rows must still decrypt.
	t.Setenv("AXON_APP_PREVIOUS_KEY", k2)
	c3, err := NewCipher(k3)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ ct, want string }{{v2FromK2, "from-k2"}, {v1FromK2, "also-k2"}} {
		got, err := c3.Decrypt(tc.ct)
		if err != nil || got != tc.want {
			t.Fatalf("Decrypt(%q) = %q, %v; want %q", tc.ct, got, err, tc.want)
		}
	}
}

func TestVerifyHashMalformed(t *testing.T) {
	c, _ := NewCipher(testKey(t))
	for _, bad := range []string{
		"",
		"argon2id$m=0,t=0,p=0$c2FsdA$",
		"argon2id$m=65536,t=0,p=4$c2FsdA$aGFzaA",
		"argon2id$m=65536,t=3,p=0$c2FsdA$aGFzaA",
		"argon2id$m=65536,t=3,p=4$c2FsdA$",
	} {
		if c.VerifyHash("password", bad) {
			t.Fatalf("malformed hash accepted: %q", bad)
		}
	}
}

func TestEncryptedScanNull(t *testing.T) {
	var e Encrypted
	if err := e.Scan(nil); err != nil {
		t.Fatalf("Scan(nil): %v", err)
	}
	if e.String() != "" {
		t.Fatalf("Scan(nil) value = %q", e.String())
	}
}
