// Package crypt provides an app-key driven cipher (AES-256-GCM encryption,
// HMAC-SHA256 signing, crypto/rand tokens) plus standalone bcrypt password
// hashing (HashPassword/VerifyPassword) that does not depend on app.key —
// crypt.md.
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
)

var (
	// ErrMissingKey means ciphertext refers to a key id / legacy key that is not
	// present in the configured keyring. It is returned explicitly instead of a
	// generic authentication failure so rotation mistakes are diagnosable.
	ErrMissingKey = errors.New("crypt: required key is not in the configured keyring")
	// ErrUnknownVersion means the ciphertext version prefix is not recognized.
	ErrUnknownVersion = errors.New("crypt: unknown ciphertext version")
)

type keyEntry struct {
	id  string
	key []byte
}

// Cipher encrypts/decrypts with a keyring: the current 32-byte app key plus
// zero or more previous keys (newest first). New ciphertext embeds a key id
// (`v3:<key-id>:<payload>`); legacy v1/v2 ciphertexts remain decryptable by
// trying the configured keys in order under GCM authentication.
type Cipher struct {
	entries []keyEntry // current first, then previous keys newest -> oldest
}

// EnvironmentPreviousKeys returns the legacy single previous key and the
// ordered multi-generation key list from AXON_APP_PREVIOUS_KEY and
// AXON_APP_PREVIOUS_KEYS (comma-separated).
func EnvironmentPreviousKeys() []string {
	var out []string
	if prev := strings.TrimSpace(os.Getenv("AXON_APP_PREVIOUS_KEY")); prev != "" {
		out = append(out, prev)
	}
	if list := os.Getenv("AXON_APP_PREVIOUS_KEYS"); list != "" {
		for _, part := range strings.Split(list, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// NewCipher parses the base64 app key (optionally prefixed "base64:") and
// builds a keyring with any AXON_APP_PREVIOUS_KEY / AXON_APP_PREVIOUS_KEYS
// previous keys.
func NewCipher(appKey string) (*Cipher, error) {
	return NewCipherKeyring(appKey, EnvironmentPreviousKeys()...)
}

// NewCipherFromConfig builds a cipher from configuration fields, merging any
// process environment previous keys as a compatibility fallback.
func NewCipherFromConfig(appKey, previousKey string, previousKeys []string) (*Cipher, error) {
	prev := make([]string, 0, 1+len(previousKeys)+2)
	if strings.TrimSpace(previousKey) != "" {
		prev = append(prev, previousKey)
	}
	prev = append(prev, previousKeys...)
	prev = append(prev, EnvironmentPreviousKeys()...)
	return NewCipherKeyring(appKey, prev...)
}

// NewCipherKeyring builds a keyring from an explicit current key and ordered
// previous keys (newest first). Invalid previous keys fail explicitly; empty
// entries are ignored and duplicate keys are de-duplicated by key material.
func NewCipherKeyring(current string, previous ...string) (*Cipher, error) {
	key, err := decodeKey(current)
	if err != nil {
		return nil, err
	}
	c := &Cipher{entries: make([]keyEntry, 0, 1+len(previous))}
	c.entries = append(c.entries, keyEntry{id: keyIDFor(key), key: key})
	seenIDs := map[string][]byte{c.entries[0].id: key}
	for i, raw := range previous {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		prevKey, err := decodeKey(raw)
		if err != nil {
			return nil, fmt.Errorf("crypt: previous key %d: %w", i, err)
		}
		id := keyIDFor(prevKey)
		if existing, ok := seenIDs[id]; ok {
			if string(existing) == string(prevKey) {
				continue // duplicate key
			}
			return nil, fmt.Errorf("crypt: key id collision %q for previous key %d", id, i)
		}
		seenIDs[id] = prevKey
		c.entries = append(c.entries, keyEntry{id: id, key: prevKey})
	}
	registerCipher(c)
	return c, nil
}

func decodeKey(s string) ([]byte, error) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "base64:"))
	if s == "" {
		return nil, errors.New("crypt: key is empty")
	}
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("crypt: key must be base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("crypt: key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

func keyIDFor(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

// KeyID returns the current key's stable ciphertext metadata id.
func (c *Cipher) KeyID() string {
	if c == nil || len(c.entries) == 0 {
		return ""
	}
	return c.entries[0].id
}

// KeyIDs returns the keyring ids in decryption order (current, newest
// previous, ..., oldest previous).
func (c *Cipher) KeyIDs() []string {
	if c == nil {
		return nil
	}
	out := make([]string, len(c.entries))
	for i, e := range c.entries {
		out[i] = e.id
	}
	return out
}

// KeyCount returns the number of generations in the keyring.
func (c *Cipher) KeyCount() int {
	if c == nil {
		return 0
	}
	return len(c.entries)
}

// Encrypt returns `v3:<key-id>:base64(nonce||ciphertext||tag)` using AES-256-GCM.
func (c *Cipher) Encrypt(plain string) (string, error) {
	if c == nil || len(c.entries) == 0 {
		return "", errors.New("crypt: no key configured")
	}
	b, err := c.EncryptBytes([]byte(plain))
	if err != nil {
		return "", err
	}
	return "v3:" + c.KeyID() + ":" + base64.StdEncoding.EncodeToString(b), nil
}

// EncryptBytes returns nonce||ciphertext||tag using AES-256-GCM with the
// current key. Binary ciphertext has no key-id metadata; DecryptBytes tries
// every keyring generation.
func (c *Cipher) EncryptBytes(plain []byte) ([]byte, error) {
	if c == nil || len(c.entries) == 0 {
		return nil, errors.New("crypt: no key configured")
	}
	gcm, err := newGCM(c.entries[0].key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// ParseCiphertextMetadata parses the version/key-id prefix of a ciphertext.
// Legacy v1/v2 return an empty key id.
func ParseCiphertextMetadata(cipherText string) (version, keyID string, err error) {
	if i := strings.Index(cipherText, ":"); i >= 0 {
		version = cipherText[:i]
		rest := cipherText[i+1:]
		switch version {
		case "v1", "v2":
			return version, "", nil
		case "v3":
			j := strings.Index(rest, ":")
			if j <= 0 || j == len(rest)-1 {
				return "", "", errors.New("crypt: malformed v3 ciphertext metadata")
			}
			return version, rest[:j], nil
		default:
			return "", "", fmt.Errorf("%w: %q", ErrUnknownVersion, version)
		}
	}
	// No prefix: legacy v1 ciphertext.
	return "v1", "", nil
}

// NeedsReencrypt reports whether ciphertext is not already a v3 value using
// the current key id. It does not authenticate the ciphertext; callers should
// decrypt before updating.
func (c *Cipher) NeedsReencrypt(cipherText string) (bool, error) {
	if c == nil || len(c.entries) == 0 {
		return false, errors.New("crypt: no key configured")
	}
	version, kid, err := ParseCiphertextMetadata(cipherText)
	if err != nil {
		return false, err
	}
	return !(version == "v3" && kid == c.KeyID()), nil
}

// Decrypt reverses Encrypt. v3 selects the exact key by key id and returns
// ErrMissingKey when absent; legacy v1/v2 try the keyring in order under GCM
// authentication and return ErrMissingKey when no configured key decrypts.
func (c *Cipher) Decrypt(cipherText string) (string, error) {
	if c == nil || len(c.entries) == 0 {
		return "", errors.New("crypt: no key configured")
	}
	version, kid, body, err := splitCiphertext(cipherText)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return "", fmt.Errorf("crypt: invalid base64 ciphertext: %w", err)
	}
	switch version {
	case "v3":
		for _, e := range c.entries {
			if e.id != kid {
				continue
			}
			plain, derr := decryptBytes(raw, e.key)
			if derr != nil {
				return "", fmt.Errorf("crypt: decrypt with key id %q: %w", kid, derr)
			}
			return string(plain), nil
		}
		return "", fmt.Errorf("%w: key id %q", ErrMissingKey, kid)
	case "v1", "v2":
		var lastErr error
		for _, e := range c.entries {
			plain, derr := decryptBytes(raw, e.key)
			if derr == nil {
				return string(plain), nil
			}
			lastErr = derr
		}
		if lastErr == nil {
			return "", fmt.Errorf("%w: %s ciphertext", ErrMissingKey, version)
		}
		return "", fmt.Errorf("%w: %s ciphertext not decryptable by configured keyring: %v", ErrMissingKey, version, lastErr)
	default:
		return "", fmt.Errorf("%w: %q", ErrUnknownVersion, version)
	}
}

// DecryptBytes reverses EncryptBytes, trying current and previous keys in
// keyring order so binary ciphertext produced before a rotation still decrypts.
func (c *Cipher) DecryptBytes(b []byte) ([]byte, error) {
	if c == nil || len(c.entries) == 0 {
		return nil, errors.New("crypt: no key configured")
	}
	var lastErr error
	for _, e := range c.entries {
		out, err := decryptBytes(b, e.key)
		if err == nil {
			return out, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, fmt.Errorf("%w: binary ciphertext", ErrMissingKey)
	}
	return nil, fmt.Errorf("%w: binary ciphertext not decryptable by configured keyring: %v", ErrMissingKey, lastErr)
}

// HMAC returns the base64 HMAC-SHA256 of data under the current key.
func (c *Cipher) HMAC(data string) string {
	if c == nil || len(c.entries) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, c.entries[0].key)
	mac.Write([]byte(data))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyHMAC verifies a base64 HMAC produced by HMAC (current or any previous
// keyring generation). Comparison is constant-time.
func (c *Cipher) VerifyHMAC(data, encoded string) bool {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	return c.VerifyHMACBytes(data, raw)
}

// VerifyHMACBytes verifies raw HMAC-SHA256 bytes against every key in the
// keyring (current first, then previous generations). Comparison is
// constant-time.
func (c *Cipher) VerifyHMACBytes(data string, mac []byte) bool {
	if c == nil || len(c.entries) == 0 || len(mac) == 0 {
		return false
	}
	for _, e := range c.entries {
		h := hmac.New(sha256.New, e.key)
		h.Write([]byte(data))
		if hmac.Equal(h.Sum(nil), mac) {
			return true
		}
	}
	return false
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

func splitCiphertext(s string) (version, keyID, body string, err error) {
	if i := strings.Index(s, ":"); i >= 0 {
		version = s[:i]
		rest := s[i+1:]
		switch version {
		case "v1", "v2":
			return version, "", rest, nil
		case "v3":
			j := strings.Index(rest, ":")
			if j <= 0 || j == len(rest)-1 {
				return "", "", "", errors.New("crypt: malformed v3 ciphertext metadata")
			}
			return version, rest[:j], rest[j+1:], nil
		default:
			return "", "", "", fmt.Errorf("%w: %q", ErrUnknownVersion, version)
		}
	}
	return "v1", "", s, nil // no prefix: legacy/current v1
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
