// Package cookie provides configurable HTTP cookie helpers: apply framework
// defaults (path/domain/secure/httpOnly/sameSite/maxAge), set/delete cookies,
// and sign or encrypt cookie values with the application cipher so clients
// cannot tamper with them - cookie.md.
package cookie

import (
	"encoding/base64"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
)

const defaultPath = "/"

// ErrNoCipher is returned when signed/encrypted cookie helpers are used
// without a configured crypt.Cipher.
var ErrNoCipher = errors.New("cookie: signed/encrypted cookies require a configured cipher")

// Manager writes cookies using configured defaults and optionally protects
// values with crypt.Cipher (HMAC-SHA256 signatures / AES-256-GCM encryption).
type Manager struct {
	path     string
	domain   string
	secure   bool
	httpOnly bool
	sameSite nethttp.SameSite
	maxAge   int
	cipher   *crypt.Cipher
}

// New builds a cookie manager from cfg. An empty path defaults to "/" and an
// empty/invalid same_site falls back to Lax; bootstrap validates config values
// up front so invalid values fail startup.
func New(cfg config.CookieConfig, cipher *crypt.Cipher) *Manager {
	path := strings.TrimSpace(cfg.Path)
	if path == "" {
		path = defaultPath
	}
	return &Manager{
		path:     path,
		domain:   cfg.Domain,
		secure:   cfg.Secure,
		httpOnly: cfg.HttpOnly,
		sameSite: parseSameSite(cfg.SameSite),
		maxAge:   cfg.MaxAge,
		cipher:   cipher,
	}
}

// Option overrides cookie attributes for one Set/Delete call.
type Option func(*writeOptions)

type writeOptions struct {
	path        string
	domain      string
	maxAge      int
	httpOnly    bool
	secure      bool
	sameSiteRaw string
	hasMaxAge   bool
	hasHttpOnly bool
	hasSecure   bool
	hasSameSite bool
}

// WithPath overrides the cookie Path attribute.
func WithPath(path string) Option {
	return func(o *writeOptions) {
		if path != "" {
			o.path = path
		}
	}
}

// WithDomain overrides the cookie Domain attribute.
func WithDomain(domain string) Option {
	return func(o *writeOptions) {
		if domain != "" {
			o.domain = domain
		}
	}
}

// WithMaxAge overrides MaxAge in seconds. Zero means a session cookie; a
// negative value deletes the cookie.
func WithMaxAge(seconds int) Option {
	return func(o *writeOptions) {
		o.maxAge = seconds
		o.hasMaxAge = true
	}
}

// WithHttpOnly overrides HttpOnly for this call.
func WithHttpOnly(v bool) Option {
	return func(o *writeOptions) {
		o.httpOnly = v
		o.hasHttpOnly = true
	}
}

// WithSecure overrides Secure for this call.
func WithSecure(v bool) Option {
	return func(o *writeOptions) {
		o.secure = v
		o.hasSecure = true
	}
}

// WithSameSite overrides SameSite ("lax", "strict", "none"); invalid values
// make Set return an error.
func WithSameSite(v string) Option {
	return func(o *writeOptions) {
		o.sameSiteRaw = v
		o.hasSameSite = true
	}
}

// Get reads a cookie from the request. Missing cookies return ("", false).
func (m *Manager) Get(gc *gin.Context, name string) (string, bool) {
	if m == nil || gc == nil || gc.Request == nil || name == "" {
		return "", false
	}
	ck, err := gc.Request.Cookie(name)
	if err != nil || ck == nil {
		return "", false
	}
	return ck.Value, true
}

// Set writes a cookie with the manager's defaults plus opts. Re-setting the
// same cookie name in one request replaces its Set-Cookie header instead of
// emitting duplicates.
func (m *Manager) Set(gc *gin.Context, name, value string, opts ...Option) error {
	if m == nil {
		return errors.New("cookie: nil manager")
	}
	if gc == nil || gc.Writer == nil {
		return errors.New("cookie: nil gin context")
	}
	if name == "" {
		return errors.New("cookie: empty cookie name")
	}
	ck, err := m.buildCookie(name, value, false, opts...)
	if err != nil {
		return err
	}
	if err := ck.Valid(); err != nil {
		return fmt.Errorf("cookie: %w", err)
	}
	m.write(gc, ck)
	return nil
}

// Delete expires a cookie immediately (Max-Age=-1 plus a past Expires).
func (m *Manager) Delete(gc *gin.Context, name string, opts ...Option) error {
	if m == nil {
		return errors.New("cookie: nil manager")
	}
	if gc == nil || gc.Writer == nil {
		return errors.New("cookie: nil gin context")
	}
	if name == "" {
		return errors.New("cookie: empty cookie name")
	}
	ck, err := m.buildCookie(name, "", true, opts...)
	if err != nil {
		return err
	}
	if err := ck.Valid(); err != nil {
		return fmt.Errorf("cookie: %w", err)
	}
	m.write(gc, ck)
	return nil
}

// SetSigned stores base64url(value).HMAC(payload) so tampering is rejected on
// read. The returned value is safe for cookie transport.
func (m *Manager) SetSigned(gc *gin.Context, name, value string, opts ...Option) error {
	if m == nil || m.cipher == nil {
		return ErrNoCipher
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(value))
	sig, ok := m.sign(payload)
	if !ok {
		return errors.New("cookie: sign value failed")
	}
	return m.Set(gc, name, payload+"."+sig, opts...)
}

// GetSigned verifies and decodes a cookie written by SetSigned. Missing,
// malformed, or tampered cookies return ("", false).
func (m *Manager) GetSigned(gc *gin.Context, name string) (string, bool) {
	if m == nil || m.cipher == nil {
		return "", false
	}
	raw, ok := m.Get(gc, name)
	if !ok {
		return "", false
	}
	payload, sig, ok := strings.Cut(raw, ".")
	if !ok {
		return "", false
	}
	if !m.verifySignature(payload, sig) {
		return "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", false
	}
	return string(decoded), true
}

// SetEncrypted encrypts value with the application cipher (AES-256-GCM,
// version-aware) before storing it in the cookie.
func (m *Manager) SetEncrypted(gc *gin.Context, name, value string, opts ...Option) error {
	if m == nil || m.cipher == nil {
		return ErrNoCipher
	}
	enc, err := m.cipher.Encrypt(value)
	if err != nil {
		return fmt.Errorf("cookie: encrypt: %w", err)
	}
	return m.Set(gc, name, enc, opts...)
}

// GetEncrypted decrypts a cookie written by SetEncrypted. Missing, tampered, or
// undecryptable cookies return ("", false).
func (m *Manager) GetEncrypted(gc *gin.Context, name string) (string, bool) {
	if m == nil || m.cipher == nil {
		return "", false
	}
	raw, ok := m.Get(gc, name)
	if !ok {
		return "", false
	}
	plain, err := m.cipher.Decrypt(raw)
	if err != nil {
		return "", false
	}
	return plain, true
}

func (m *Manager) buildCookie(name, value string, deleting bool, opts ...Option) (*nethttp.Cookie, error) {
	var o writeOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	path := m.path
	if o.path != "" {
		path = o.path
	}
	domain := m.domain
	if o.domain != "" {
		domain = o.domain
	}
	maxAge := m.maxAge
	if o.hasMaxAge {
		maxAge = o.maxAge
	}
	httpOnly := m.httpOnly
	if o.hasHttpOnly {
		httpOnly = o.httpOnly
	}
	secure := m.secure
	if o.hasSecure {
		secure = o.secure
	}
	sameSite := m.sameSite
	if o.hasSameSite {
		ss, err := parseSameSiteStrict(o.sameSiteRaw)
		if err != nil {
			return nil, err
		}
		sameSite = ss
	}
	// SameSite=None cookies are rejected by browsers unless Secure is set.
	if sameSite == nethttp.SameSiteNoneMode && !secure {
		return nil, errors.New("cookie: SameSite=None requires Secure")
	}
	ck := &nethttp.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		Domain:   domain,
		MaxAge:   maxAge,
		HttpOnly: httpOnly,
		Secure:   secure,
		SameSite: sameSite,
	}
	if deleting {
		ck.Value = ""
		ck.MaxAge = -1
		ck.Expires = time.Unix(1, 0).UTC()
	}
	return ck, nil
}

func (m *Manager) sign(payload string) (string, bool) {
	enc := m.cipher.HMAC(payload)
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(raw), true
}

// verifySignature accepts HMACs produced by the current key or any previous
// keyring generation (cookie rotation compatibility), comparing in constant
// time for every candidate key.
func (m *Manager) verifySignature(payload, sig string) bool {
	if m == nil || m.cipher == nil {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	return m.cipher.VerifyHMACBytes(payload, raw)
}

// write replaces any existing Set-Cookie header with the same cookie name so
// repeated writes in one request do not emit duplicate headers.
func (m *Manager) write(gc *gin.Context, ck *nethttp.Cookie) {
	h := gc.Writer.Header()
	prefix := ck.Name + "="
	existing := append([]string(nil), h.Values("Set-Cookie")...)
	h.Del("Set-Cookie")
	for _, v := range existing {
		if strings.HasPrefix(v, prefix) {
			continue
		}
		h.Add("Set-Cookie", v)
	}
	nethttp.SetCookie(gc.Writer, ck)
}

func parseSameSite(v string) nethttp.SameSite {
	ss, err := parseSameSiteStrict(v)
	if err != nil {
		return nethttp.SameSiteLaxMode
	}
	return ss
}

func parseSameSiteStrict(v string) (nethttp.SameSite, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "lax":
		return nethttp.SameSiteLaxMode, nil
	case "strict":
		return nethttp.SameSiteStrictMode, nil
	case "none":
		return nethttp.SameSiteNoneMode, nil
	default:
		return 0, fmt.Errorf("cookie: invalid same_site %q (want lax|strict|none)", v)
	}
}
