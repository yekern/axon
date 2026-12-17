package crypt

import (
	"strings"
	"testing"
)

func TestHashPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$2") {
		t.Fatalf("not a bcrypt hash: %q", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Fatalf("hash leaked plaintext: %q", hash)
	}
	second, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("HashPassword(second): %v", err)
	}
	if hash == second {
		t.Fatal("two hashes of the same password should use different salts")
	}
}

func TestVerifyPassword(t *testing.T) {
	hash, err := HashPassword("s3cret-password")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword("s3cret-password", hash) {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatal("wrong password accepted")
	}
	for _, bad := range []string{
		"",
		"not-a-bcrypt-hash",
		"$2a$10$truncated",
		hash[:len(hash)-1],
	} {
		if VerifyPassword("s3cret-password", bad) {
			t.Fatalf("malformed hash accepted: %q", bad)
		}
	}
}

func TestPasswordBcryptLengthLimit(t *testing.T) {
	long := strings.Repeat("a", 73)
	if _, err := HashPassword(long); err == nil {
		t.Fatal("HashPassword accepted >72 bytes; bcrypt would truncate or reject")
	}
	hash, err := HashPassword(strings.Repeat("a", 72))
	if err != nil {
		t.Fatalf("HashPassword(72 bytes): %v", err)
	}
	if !VerifyPassword(strings.Repeat("a", 72), hash) {
		t.Fatal("72-byte password rejected")
	}
	if VerifyPassword(long, hash) {
		t.Fatal("VerifyPassword accepted >72 bytes")
	}
}
