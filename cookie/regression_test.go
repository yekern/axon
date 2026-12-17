package cookie

import (
	"net/http/httptest"
	"testing"

	"github.com/yekern/axon/config"
)

func TestSameSiteNoneRequiresSecureOption(t *testing.T) {
	mgr := New(config.CookieConfig{Path: "/", HttpOnly: true, SameSite: "lax"}, nil)
	rec := httptest.NewRecorder()
	if err := mgr.Set(newGin(rec), "pref", "x", WithSameSite("none")); err == nil {
		t.Fatal("SameSite=None without Secure should error")
	}
	secureMgr := New(config.CookieConfig{Path: "/", Secure: true, HttpOnly: true}, nil)
	if err := secureMgr.Set(newGin(rec), "pref", "x", WithSameSite("none")); err != nil {
		t.Fatalf("SameSite=None with Secure: %v", err)
	}
	// WithSecure(false) on a SameSite=None manager must also be rejected.
	noneMgr := New(config.CookieConfig{Path: "/", Secure: true, SameSite: "none"}, nil)
	if err := noneMgr.Set(newGin(rec), "pref", "x", WithSecure(false)); err == nil {
		t.Fatal("clearing Secure on SameSite=None should error")
	}
}
