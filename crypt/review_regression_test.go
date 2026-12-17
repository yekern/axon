package crypt

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestDecryptRejectsWrongKeyAndTamperedCiphertext(t *testing.T) {
	c1, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	ct, err := c1.Encrypt("secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Decrypt(ct); err == nil {
		t.Fatal("wrong key decrypted ciphertext")
	}
	prefix := "v3:" + c1.KeyID() + ":"
	if !strings.HasPrefix(ct, prefix) {
		t.Fatalf("ciphertext = %q", ct)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ct, prefix))
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	tampered := prefix + base64.StdEncoding.EncodeToString(raw)
	if _, err := c1.Decrypt(tampered); err == nil {
		t.Fatal("tampered ciphertext decrypted successfully")
	}
}
