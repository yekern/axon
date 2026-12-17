package crypt

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// maxBcryptPasswordBytes is bcrypt's hard input limit; longer inputs are
// rejected rather than silently truncated.
const maxBcryptPasswordBytes = 72

// HashPassword returns a bcrypt hash (golang.org/x/crypto/bcrypt) of plain
// using bcrypt.DefaultCost. Password hashing is intentionally independent of
// the application key (app.key): it is a one-way user-password operation, not
// field encryption. bcrypt's 72-byte input limit is enforced explicitly.
func HashPassword(plain string) (string, error) {
	if len(plain) > maxBcryptPasswordBytes {
		return "", errors.New("crypt: password exceeds bcrypt 72-byte limit")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("crypt: hash password: %w", err)
	}
	return string(hash), nil
}

// VerifyPassword reports whether plain matches a bcrypt hash produced by
// HashPassword (or another compatible bcrypt implementation). Mismatches,
// malformed hashes, and inputs beyond bcrypt's 72-byte limit return false;
// callers should return a generic authentication error without exposing which
// check failed.
func VerifyPassword(plain, hash string) bool {
	if hash == "" || len(plain) > maxBcryptPasswordBytes {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}
