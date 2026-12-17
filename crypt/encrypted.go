package crypt

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync/atomic"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// defaultCipher is the cipher used by the legacy Encrypted.Value/Scan API when
// no Application cipher is available (direct non-GORM use and unscoped DBs).
// GORM operations on an Application-scoped connection resolve the cipher from
// the statement context first.
var defaultCipher atomic.Pointer[Cipher]

// Default returns the currently installed default cipher, or nil when none is
// configured.
func Default() *Cipher { return defaultCipher.Load() }

// SetDefault installs the cipher used by legacy Encrypted fields. Called once
// from bootstrap.assemble for process-global compatibility.
func SetDefault(c *Cipher) {
	defaultCipher.Store(c)
	if c != nil {
		registerCipher(c)
	}
}

// CompareAndSwapDefault replaces old with next only when old is still the
// current default cipher. Bootstrap uses it for owner-checked rollback/close so
// a later application's cipher is never clobbered.
func CompareAndSwapDefault(old, next *Cipher) bool {
	return defaultCipher.CompareAndSwap(old, next)
}

type cipherContextKey struct{}

// WithCipher attaches an Application/DB-scoped cipher to ctx for GORM
// encrypted-field writes. Database callbacks inject the connection scope
// cipher before SQL construction.
func WithCipher(ctx context.Context, c *Cipher) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, cipherContextKey{}, c)
}

// CipherFromContext returns the cipher attached by WithCipher, or nil.
func CipherFromContext(ctx context.Context) *Cipher {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(cipherContextKey{}).(*Cipher)
	return c
}

// Encrypted is a GORM field type: it encrypts on write and decrypts on read,
// so model fields stay plaintext to business code while the column stores
// ciphertext. Application-scoped GORM connections use the connection's cipher
// (via GormValue/context) and key-id metadata resolves reads across generations.
type Encrypted struct {
	value string
}

// NewEncrypted builds an Encrypted field from plaintext.
func NewEncrypted(plain string) Encrypted { return Encrypted{value: plain} }

// String returns the decrypted plaintext.
func (e Encrypted) String() string { return e.value }

// GormDataType keeps schema parsing independent from the process-global default
// cipher and forces a string column for ciphertext metadata.
func (Encrypted) GormDataType() string { return "string" }

// Value encrypts the plaintext for direct driver.Valuer use (legacy/non-GORM).
// GORM uses GormValue so the DB/Application cipher scope can be applied.
func (e Encrypted) Value() (driver.Value, error) {
	c := Default()
	if c == nil {
		return nil, errors.New("crypt: no default cipher (call crypt.SetDefault in bootstrap)")
	}
	return c.Encrypt(e.value)
}

type encryptedValueError struct{ err error }

func (e encryptedValueError) Value() (driver.Value, error) { return nil, e.err }

// GormValue implements gorm.Valuer for writes: the cipher attached to the
// statement context (database Scope) wins, with crypt.Default as compatibility
// fallback for unscoped connections.
func (e Encrypted) GormValue(ctx context.Context, _ *gorm.DB) clause.Expr {
	c := CipherFromContext(ctx)
	if c == nil {
		c = Default()
	}
	if c == nil {
		return clause.Expr{SQL: "?", Vars: []any{encryptedValueError{
			err: errors.New("crypt: no cipher configured for encrypted field (bind DB scope cipher or call crypt.SetDefault)"),
		}}}
	}
	enc, err := c.Encrypt(e.value)
	if err != nil {
		return clause.Expr{SQL: "?", Vars: []any{encryptedValueError{err: err}}}
	}
	return clause.Expr{SQL: "?", Vars: []any{enc}}
}

// Scan decrypts a stored value into the plaintext. v3 ciphertext resolves the
// exact key id from the registered ciphers (so concurrent Applications do not
// depend on crypt.Default); legacy v1/v2 ciphertext keeps the Default cipher
// compatibility path.
func (e *Encrypted) Scan(src any) error {
	if src == nil {
		e.value = ""
		return nil
	}
	if b, ok := src.([]byte); ok && b == nil {
		e.value = ""
		return nil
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
	plain, err := decryptForScan(s)
	if err != nil {
		return err
	}
	e.value = plain
	return nil
}

func decryptForScan(s string) (string, error) {
	version, kid, err := ParseCiphertextMetadata(s)
	if err != nil {
		return "", err
	}
	if version == "v3" {
		if c := cipherForKeyID(kid); c != nil {
			return c.Decrypt(s)
		}
		if c := Default(); c != nil {
			return c.Decrypt(s)
		}
		return "", fmt.Errorf("%w: key id %q is not registered", ErrMissingKey, kid)
	}
	if c := Default(); c != nil {
		return c.Decrypt(s)
	}
	return "", fmt.Errorf("%w: no cipher available for legacy ciphertext", ErrMissingKey)
}
