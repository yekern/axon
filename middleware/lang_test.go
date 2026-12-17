package middleware_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
)

func testI18nManager(t *testing.T) *i18n.Manager {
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

// TestLangMiddleware verifies the resolve order: ?lang= → Accept-Language →
// default.
func TestLangMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.SetI18n(testI18nManager(t))
	r.Use(middleware.Lang("zh"))
	r.GET("/hello", func(c *router.Context) { c.String(200, c.T("hello")) })

	cases := []struct {
		name   string
		query  string
		header string
		want   string
	}{
		{"query lang", "?lang=en", "", "Hello"},
		{"query base", "?lang=en-US", "", "Hello"},
		{"invalid query falls back", "?lang=!!!not-a-tag", "", "你好"},
		{"accept-language", "", "en-US,en;q=0.9", "Hello"},
		{"default", "", "", "你好"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/hello"+tc.query, nil)
			if tc.header != "" {
				req.Header.Set("Accept-Language", tc.header)
			}
			w := httptest.NewRecorder()
			r.Handler().ServeHTTP(w, req)
			if w.Body.String() != tc.want {
				t.Fatalf("body = %q, want %q", w.Body.String(), tc.want)
			}
		})
	}
}

func TestLangOversizedInputFallsBack(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := router.NewRouter("")
	r.SetI18n(testI18nManager(t))
	r.Use(middleware.Lang("zh"))
	r.GET("/hello", func(c *router.Context) { c.String(200, c.T("hello")) })

	req := httptest.NewRequest("GET", "/hello?lang="+strings.Repeat("x", 5000), nil)
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	if w.Body.String() != "你好" {
		t.Fatalf("oversized lang body = %q, want default 你好", w.Body.String())
	}
}
