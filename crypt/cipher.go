// Package crypt provides an app-key driven cipher: AES-256-GCM encryption,
// HMAC-SHA256 signing, fixed argon2id password hashing, and crypto/rand tokens
// — crypt.md.
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Cipher encrypts/decrypts with a 32-byte app key. An optional previous key
// (AXON_APP_PREVIOUS_KEY, temporary) lets ciphertext produced before a key
// rotation still decrypt after the new key is installed.
type Cipher struct {
	key      []byte
	previous []byte
}

// NewCipher parses the base64 app key (optionally prefixed "base64:") and
// validates it is exactly 32 bytes. AXON_APP_PREVIOUS_KEY, when set, becomes
// the previous key for decrypting old ciphertext during a rotation.
func NewCipher(appKey string) (*Cipher, error) {
	key, err := decodeKey(appKey)
	if err != nil {
		return nil, err
	}
	c := &Cipher{key: key}
	if prev := os.Getenv("AXON_APP_PREVIOUS_KEY"); prev != "" {
		if c.previous, err = decodeKey(prev); err != nil {
			return nil, fmt.Errorf("crypt: AXON_APP_PREVIOUS_KEY: %w", err)
		}
	}
	return c, nil
}

func decodeKey(s string) ([]byte, error) {
	s = strings.TrimPrefix(s, "base64:")
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("crypt: key must be base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("crypt: key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

// Encrypt returns "v<N>:base64(nonce||ciphertext||tag)" using AES-256-GCM.
func (c *Cipher) Encrypt(plain string) (string, error) {
	b, err := c.EncryptBytes([]byte(plain))
	if err != nil {
		return "", err
	}
	return c.currentVersion() + ":" + base64.StdEncoding.EncodeToString(b), nil
}

// EncryptBytes returns nonce||ciphertext||tag using AES-256-GCM.
func (c *Cipher) EncryptBytes(plain []byte) ([]byte, error) {
	gcm, err := newGCM(c.key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// Decrypt reverses Encrypt, selecting the key by version prefix.
func (c *Cipher) Decrypt(cipherText string) (string, error) {
	version, body := splitVersion(cipherText)
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", fmt.Errorf("crypt: invalid base64 ciphertext: %w", err)
	}
	key, err := c.keyFor(version)
	if err != nil {
		return "", err
	}
	// The version prefix alone cannot distinguish keys across multiple key
	// rotations (with only current+previous keys available). GCM authentication
	// makes trying the other known key safe: only the matching key decrypts.
	var lastErr error
	for _, k := range c.candidateKeys(key) {
		b, derr := decryptBytes(raw, k)
		if derr == nil {
			return string(b), nil
		}
		lastErr = derr
	}
	return "", lastErr
}

// candidateKeys returns the primary key followed by the other known keys
// (current + previous), de-duplicated.
func (c *Cipher) candidateKeys(primary []byte) [][]byte {
	keys := [][]byte{primary}
	for _, k := range [][]byte{c.key, c.previous} {
		if len(k) == 0 {
			continue
		}
		dup := false
		for _, existing := range keys {
			if string(existing) == string(k) {
				dup = true
				break
			}
		}
		if !dup {
			keys = append(keys, k)
		}
	}
	return keys
}

// DecryptBytes reverses EncryptBytes, trying current and previous keys so
// binary ciphertext produced before a key rotation still decrypts.
func (c *Cipher) DecryptBytes(b []byte) ([]byte, error) {
	var lastErr error
	for _, k := range c.candidateKeys(c.key) {
		out, err := decryptBytes(b, k)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, errors.New("crypt: no key configured")
	}
	return nil, lastErr
}

// HMAC returns the base64 HMAC-SHA256 of data under the app key.
func (c *Cipher) HMAC(data string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Hash returns an argon2id password hash (PHC-style) with fixed parameters
// (t=3, m=64MiB, p=4). The algorithm is not configurable (crypt.md §2).
func (c *Cipher) Hash(plain string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(plain), salt, 3, 64*1024, 4, 32)
	return fmt.Sprintf("argon2id$m=%d,t=%d,p=%d$%s$%s",
		64*1024, 3, 4,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash)), nil
}

// VerifyHash reports whether plain matches a Hash output (constant-time).
func (c *Cipher) VerifyHash(plain, hash string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "argon2id" {
		return false
	}
	var m, t, p uint32
	if _, err := fmt.Sscanf(parts[1], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 || len(salt) == 0 {
		return false
	}
	// Reject malformed/absurd parameters before argon2 allocates or panics.
	// Tight caps keep a corrupted/untrusted hash from forcing gigabytes of
	// allocation or minutes of CPU work.
	if t == 0 || t > 10 || m == 0 || m > 256*1024 || p == 0 || p > 16 {
		return false
	}
	actual := argon2.IDKey([]byte(plain), salt, t, m, uint8(p), uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// Random returns n random bytes base64url-encoded (tokens/ids). It does not
// depend on the app key, so session/CSRF id generation can call it directly.
func Random(n int) (string, error) {
	b, err := randomBytes(n)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomBytes(n int) ([]byte, error) {
	if n < 0 {
		return nil, fmt.Errorf("crypt: random length must be >= 0, got %d", n)
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// Random returns n random bytes base64url-encoded (tokens/ids).
func (c *Cipher) Random(n int) (string, error) {
	return Random(n)
}

// RandomHex returns n random bytes hex-encoded (2n hex characters), used for
// CSRF tokens and other hex identifiers.
func RandomHex(n int) (string, error) {
	b, err := randomBytes(n)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RandomBytes returns n cryptographically random bytes.
func (c *Cipher) RandomBytes(n int) ([]byte, error) {
	return randomBytes(n)
}

// currentVersion reports the version prefix for new ciphertext: v1 until a
// previous key is present, then v2 (the previous key owns v1).
func (c *Cipher) currentVersion() string {
	if c.previous != nil {
		return "v2"
	}
	return "v1"
}

// keyFor resolves the key for a version prefix.
func (c *Cipher) keyFor(version string) ([]byte, error) {
	switch version {
	case "v1":
		if c.previous != nil {
			return c.previous, nil
		}
		return c.key, nil
	case "v2":
		return c.key, nil
	default:
		return nil, fmt.Errorf("crypt: unknown key version %q", version)
	}
}

func splitVersion(s string) (version, body string) {
	if i := strings.Index(s, ":"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return "v1", s // no prefix: legacy/current
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func decryptBytes(b, key []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(b) < ns {
		return nil, errors.New("crypt: ciphertext too short")
	}
	return gcm.Open(nil, b[:ns], b[ns:], nil)
}
