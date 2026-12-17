package cookie

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
)

func init() { gin.SetMode(gin.TestMode) }

func testCipher(t *testing.T) *crypt.Cipher {
	t.Helper()
	c, err := crypt.NewCipher(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	return c
}

func newGin(w http.ResponseWriter, cookies ...*http.Cookie) *gin.Context {
	gc, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	gc.Request = req
	return gc
}

func responseCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == name {
			return ck
		}
	}
	t.Fatalf("cookie %q not set; Set-Cookie=%v", name, rec.Header().Values("Set-Cookie"))
	return nil
}

func TestSetGetDelete(t *testing.T) {
	mgr := New(config.CookieConfig{
		Path: "/app", Domain: "example.test", Secure: true, HttpOnly: true,
		SameSite: "strict", MaxAge: 60,
	}, testCipher(t))

	rec := httptest.NewRecorder()
	if err := mgr.Set(newGin(rec), "theme", "dark"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	ck := responseCookie(t, rec, "theme")
	if ck.Value != "dark" || ck.Path != "/app" || ck.Domain != "example.test" || !ck.Secure || !ck.HttpOnly || ck.MaxAge != 60 || ck.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie attributes = %+v", ck)
	}

	rec2 := httptest.NewRecorder()
	got, ok := mgr.Get(newGin(rec2, ck), "theme")
	if !ok || got != "dark" {
		t.Fatalf("Get = %q, %v", got, ok)
	}
	if v, ok := mgr.Get(newGin(rec2), "missing"); ok || v != "" {
		t.Fatalf("Get(missing) = %q, %v", v, ok)
	}

	if err := mgr.Delete(newGin(rec2), "theme"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	del := responseCookie(t, rec2, "theme")
	if del.Value != "" || del.MaxAge != -1 || del.Expires.IsZero() {
		t.Fatalf("deleted cookie = %+v", del)
	}
}

func TestSetReplacesDuplicateHeader(t *testing.T) {
	mgr := New(config.CookieConfig{Path: "/", HttpOnly: true}, nil)
	rec := httptest.NewRecorder()
	gc := newGin(rec)
	if err := mgr.Set(gc, "pref", "a"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Set(gc, "pref", "b"); err != nil {
		t.Fatal(err)
	}
	values := rec.Header().Values("Set-Cookie")
	if len(values) != 1 || !strings.HasPrefix(values[0], "pref=b") {
		t.Fatalf("Set-Cookie headers = %v, want single updated cookie", values)
	}
}

func TestOptionsAndValidation(t *testing.T) {
	mgr := New(config.CookieConfig{Path: "/", HttpOnly: true, Secure: true, SameSite: "lax", MaxAge: 3600}, nil)
	rec := httptest.NewRecorder()
	if err := mgr.Set(newGin(rec), "session_pref", "x", WithMaxAge(0), WithHttpOnly(false), WithSecure(false), WithSameSite("strict"), WithPath("/api")); err != nil {
		t.Fatalf("Set with options: %v", err)
	}
	ck := responseCookie(t, rec, "session_pref")
	if ck.MaxAge != 0 || ck.HttpOnly || ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api" {
		t.Fatalf("overridden cookie = %+v", ck)
	}

	if err := mgr.Set(newGin(rec), "bad", "x", WithSameSite("bogus")); err == nil {
		t.Fatal("invalid same_site should error")
	}
	if err := mgr.Set(newGin(rec), "", "x"); err == nil {
		t.Fatal("empty cookie name should error")
	}
	if err := mgr.Set(newGin(rec), "bad_value", "a\nb"); err == nil {
		t.Fatal("invalid cookie value should error")
	}
}

func TestSignedCookies(t *testing.T) {
	mgr := New(config.CookieConfig{Path: "/", HttpOnly: true}, testCipher(t))
	rec := httptest.NewRecorder()
	if err := mgr.SetSigned(newGin(rec), "remember", "user=42;role=admin", WithMaxAge(300)); err != nil {
		t.Fatalf("SetSigned: %v", err)
	}
	ck := responseCookie(t, rec, "remember")
	if strings.ContainsAny(ck.Value, " ;\"\\,") {
		t.Fatalf("signed cookie value not transport-safe: %q", ck.Value)
	}
	if got, ok := mgr.GetSigned(newGin(httptest.NewRecorder(), ck), "remember"); !ok || got != "user=42;role=admin" {
		t.Fatalf("GetSigned = %q, %v", got, ok)
	}

	// Tampering invalidates the signature.
	tampered := *ck
	tampered.Value = ck.Value[:len(ck.Value)-1] + "X"
	if got, ok := mgr.GetSigned(newGin(httptest.NewRecorder(), &tampered), "remember"); ok || got != "" {
		t.Fatalf("tampered signed cookie accepted: %q", got)
	}
	if _, ok := mgr.GetSigned(newGin(httptest.NewRecorder()), "remember"); ok {
		t.Fatal("missing signed cookie should not verify")
	}

	// Empty values still round-trip.
	recEmpty := httptest.NewRecorder()
	if err := mgr.SetSigned(newGin(recEmpty), "empty", ""); err != nil {
		t.Fatalf("SetSigned(empty): %v", err)
	}
	if got, ok := mgr.GetSigned(newGin(httptest.NewRecorder(), responseCookie(t, recEmpty, "empty")), "empty"); !ok || got != "" {
		t.Fatalf("empty signed = %q, %v", got, ok)
	}

	noCipher := New(config.CookieConfig{Path: "/"}, nil)
	if err := noCipher.SetSigned(newGin(httptest.NewRecorder()), "k", "v"); err != ErrNoCipher {
		t.Fatalf("SetSigned without cipher err = %v, want ErrNoCipher", err)
	}
}

func TestEncryptedCookies(t *testing.T) {
	mgr := New(config.CookieConfig{Path: "/", HttpOnly: true}, testCipher(t))
	rec := httptest.NewRecorder()
	if err := mgr.SetEncrypted(newGin(rec), "prefs", "theme=dark&lang=zh", WithMaxAge(60)); err != nil {
		t.Fatalf("SetEncrypted: %v", err)
	}
	ck := responseCookie(t, rec, "prefs")
	if !strings.HasPrefix(ck.Value, "v3:") || !strings.Contains(ck.Value, "v3:") {
		t.Fatalf("encrypted cookie value = %q, want v3 key-id metadata prefix", ck.Value)
	}
	if strings.Contains(ck.Value, "theme=dark") {
		t.Fatalf("plaintext leaked into cookie: %q", ck.Value)
	}
	if got, ok := mgr.GetEncrypted(newGin(httptest.NewRecorder(), ck), "prefs"); !ok || got != "theme=dark&lang=zh" {
		t.Fatalf("GetEncrypted = %q, %v", got, ok)
	}
	tampered := *ck
	tampered.Value = ck.Value[:len(ck.Value)-2] + "AA"
	if got, ok := mgr.GetEncrypted(newGin(httptest.NewRecorder(), &tampered), "prefs"); ok || got != "" {
		t.Fatalf("tampered encrypted cookie accepted: %q", got)
	}
	noCipher := New(config.CookieConfig{Path: "/"}, nil)
	if err := noCipher.SetEncrypted(newGin(httptest.NewRecorder()), "k", "v"); err != ErrNoCipher {
		t.Fatalf("SetEncrypted without cipher err = %v, want ErrNoCipher", err)
	}
	// A cookie signed with a different key must not validate/decrypt.
	other := New(config.CookieConfig{Path: "/"}, mustCipher(t))
	recOther := httptest.NewRecorder()
	if err := other.SetEncrypted(newGin(recOther), "prefs", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.GetEncrypted(newGin(httptest.NewRecorder(), responseCookie(t, recOther, "prefs")), "prefs"); ok {
		t.Fatal("cookie encrypted with another key decrypted")
	}
}

func mustCipher(t *testing.T) *crypt.Cipher {
	t.Helper()
	c, err := crypt.NewCipher(base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSignedAndEncryptedCookiePreviousKey(t *testing.T) {
	oldCipher, err := crypt.NewCipher(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	newCipher, err := crypt.NewCipherKeyring(
		base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210")),
		base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")),
	)
	if err != nil {
		t.Fatal(err)
	}
	oldMgr := New(config.CookieConfig{Path: "/", HttpOnly: true}, oldCipher)
	newMgr := New(config.CookieConfig{Path: "/", HttpOnly: true}, newCipher)

	// Signed cookie produced under the old key must verify under the keyring.
	rec := httptest.NewRecorder()
	if err := oldMgr.SetSigned(newGin(rec), "prefs", "dark-old"); err != nil {
		t.Fatalf("old SetSigned: %v", err)
	}
	ckOld := responseCookie(t, rec, "prefs")
	if got, ok := newMgr.GetSigned(newGin(httptest.NewRecorder(), ckOld), "prefs"); !ok || got != "dark-old" {
		t.Fatalf("new keyring GetSigned old cookie = %q, %v", got, ok)
	}

	// New signed cookie verifies with the keyring, but not with old-only key.
	recNew := httptest.NewRecorder()
	if err := newMgr.SetSigned(newGin(recNew), "prefs", "dark-new"); err != nil {
		t.Fatalf("new SetSigned: %v", err)
	}
	ckNew := responseCookie(t, recNew, "prefs")
	if got, ok := newMgr.GetSigned(newGin(httptest.NewRecorder(), ckNew), "prefs"); !ok || got != "dark-new" {
		t.Fatalf("new keyring GetSigned new cookie = %q, %v", got, ok)
	}
	if _, ok := oldMgr.GetSigned(newGin(httptest.NewRecorder(), ckNew), "prefs"); ok {
		t.Fatal("old-only cipher verified a cookie signed with the new key")
	}

	// Encrypted cookies follow the same keyring rotation.
	recEncOld := httptest.NewRecorder()
	if err := oldMgr.SetEncrypted(newGin(recEncOld), "theme", "light-old"); err != nil {
		t.Fatal(err)
	}
	if got, ok := newMgr.GetEncrypted(newGin(httptest.NewRecorder(), responseCookie(t, recEncOld, "theme")), "theme"); !ok || got != "light-old" {
		t.Fatalf("new keyring GetEncrypted old cookie = %q, %v", got, ok)
	}
	recEncNew := httptest.NewRecorder()
	if err := newMgr.SetEncrypted(newGin(recEncNew), "theme", "light-new"); err != nil {
		t.Fatal(err)
	}
	ckEncNew := responseCookie(t, recEncNew, "theme")
	if !strings.HasPrefix(ckEncNew.Value, "v3:"+newCipher.KeyID()+":") {
		t.Fatalf("new encrypted cookie = %q, want v3 key id %q", ckEncNew.Value, newCipher.KeyID())
	}
	if _, ok := oldMgr.GetEncrypted(newGin(httptest.NewRecorder(), ckEncNew), "theme"); ok {
		t.Fatal("old-only cipher decrypted a cookie encrypted with the new key")
	}
}

func TestDefaultAttributes(t *testing.T) {
	mgr := New(config.CookieConfig{}, nil)
	rec := httptest.NewRecorder()
	if err := mgr.Set(newGin(rec), "k", "v"); err != nil {
		t.Fatal(err)
	}
	ck := responseCookie(t, rec, "k")
	if ck.Path != "/" || ck.MaxAge != 0 || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("default cookie attributes = %+v", ck)
	}
	// Delete uses past Expires for compatibility with older clients.
	recDel := httptest.NewRecorder()
	if err := mgr.Delete(newGin(recDel), "k"); err != nil {
		t.Fatal(err)
	}
	if ck := responseCookie(t, recDel, "k"); ck.MaxAge != -1 || !ck.Expires.Before(time.Now()) {
		t.Fatalf("delete cookie = %+v", ck)
	}
}
