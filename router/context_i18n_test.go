package router

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/i18n"
)

func testI18n(t *testing.T) *i18n.Manager {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zh.toml"), []byte(`hello = "你好"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "en.toml"), []byte(`hello = "Hello"`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := i18n.New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestContextI18n(t *testing.T) {
	r := newTestRouter(t)
	r.SetI18n(testI18n(t))

	r.GET("/hello", func(c *Context) {
		c.SetLang("en")
		c.String(200, c.T("hello"))
	})
	r.GET("/lang", func(c *Context) {
		c.SetLang("zh")
		c.String(200, c.Lang())
	})

	w := doRequest(t, r, "GET", "/hello")
	if w.Body.String() != "Hello" {
		t.Fatalf("T = %q, want Hello", w.Body.String())
	}

	w = doRequest(t, r, "GET", "/lang")
	if w.Body.String() != "zh" {
		t.Fatalf("Lang = %q, want zh", w.Body.String())
	}
}

// TestFailLocalize verifies c.Fail localizes the message via MsgID.
func TestFailLocalize(t *testing.T) {
	r := newTestRouter(t)
	r.SetI18n(testI18n(t))
	r.GET("/fail", func(c *Context) {
		c.SetLang("en")
		c.Fail(&axonhttp.Error{Code: 10004, HTTP: 404, MsgID: "hello", Message: "not found"})
	})

	w := doRequest(t, r, "GET", "/fail")
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["message"] != "Hello" {
		t.Fatalf("message = %v, want localized \"Hello\"", body["message"])
	}
}

// TestFailLocalizeMiss verifies a missing translation key falls back to
// Error.Message (not the raw msgID).
func TestFailLocalizeMiss(t *testing.T) {
	r := newTestRouter(t)
	r.SetI18n(testI18n(t))
	r.GET("/fail", func(c *Context) {
		c.SetLang("en")
		c.Fail(&axonhttp.Error{Code: 10004, HTTP: 404, MsgID: "unknown.key", Message: "not found"})
	})

	w := doRequest(t, r, "GET", "/fail")
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["message"] != "not found" {
		t.Fatalf("message = %v, want fallback \"not found\"", body["message"])
	}
}
