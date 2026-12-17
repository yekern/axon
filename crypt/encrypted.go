package crypt

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"sync/atomic"
)

// defaultCipher is the cipher used by the Encrypted gorm type. Valuer/Scanner
// are methods on the field type itself, so they cannot receive an injected
// dependency; SetDefault bridges the assembled cipher to the type (the one
// necessary global in an otherwise flat-assembly design). It is atomic so
// concurrent Encrypted.Value/Scan calls and bootstrap rollback never race.
var defaultCipher atomic.Pointer[Cipher]

// Default returns the currently installed default cipher, or nil when none is
// configured.
func Default() *Cipher { return defaultCipher.Load() }

// SetDefault installs the cipher used by Encrypted field encryption. Called
// once from bootstrap.assemble.
func SetDefault(c *Cipher) { defaultCipher.Store(c) }

// CompareAndSwapDefault replaces old with next only when old is still the
// current default cipher. Bootstrap uses it for owner-checked rollback/close so
// a later application's cipher is never clobbered.
func CompareAndSwapDefault(old, next *Cipher) bool {
	return defaultCipher.CompareAndSwap(old, next)
}

// Encrypted is a gorm field type: it encrypts on write (driver.Valuer) and
// decrypts on read (sql.Scanner), so model fields stay plaintext to business
// code while the column stores ciphertext.
type Encrypted struct {
	value string
}

// NewEncrypted builds an Encrypted field from plaintext.
func NewEncrypted(plain string) Encrypted { return Encrypted{value: plain} }

// String returns the decrypted plaintext.
func (e Encrypted) String() string { return e.value }

// Value encrypts the plaintext for storage.
func (e Encrypted) Value() (driver.Value, error) {
	c := Default()
	if c == nil {
		return nil, errors.New("crypt: no default cipher (call crypt.SetDefault in bootstrap)")
	}
	return c.Encrypt(e.value)
}

// Scan decrypts a stored value into the plaintext.
func (e *Encrypted) Scan(src any) error {
	if src == nil {
		e.value = ""
		return nil
	}
	if b, ok := src.([]byte); ok && b == nil {
		e.value = ""
		return nil
	}
	c := Default()
	if c == nil {
		return errors.New("crypt: no default cipher (call crypt.SetDefault in bootstrap)")
	}
	var s string
	switch v := src.(type) {
	case string:
		s = v
	case []byte:
		s = string(v)
	default:
		return fmt.Errorf("crypt: cannot scan %T", src)
	}
	plain, err := c.Decrypt(s)
	if err != nil {
		return err
	}
	e.value = plain
	return nil
}
