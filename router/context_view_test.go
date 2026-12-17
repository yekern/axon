package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/csrf"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/view"
)

func setupViewTest(t *testing.T) (*i18n.Manager, *session.Manager, *view.Renderer) {
	t.Helper()
	locDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(locDir, "zh.toml"), []byte(`hello = "你好"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locDir, "en.toml"), []byte(`hello = "Hello"`), 0o644); err != nil {
		t.Fatal(err)
	}
	trans, err := i18n.New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: locDir})
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	viewDir := t.TempDir()
	mustWrite := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(viewDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("layout.html", `{{define "base"}}<html>{{template "content" .}}</html>{{end}}`)
	mustWrite("home.html", `{{define "content"}}{{t "hello"}}|{{csrf}}|{{url "user.show" .Params}}|{{asset "app.css"}}{{end}}`)
	mustWrite("badurl.html", `PRE{{url "missing.route" .}}`)
	mustWrite("nose.html", `{{define "content"}}[{{csrf}}]{{end}}`)
	mustWrite("conc.html", `{{define "content"}}{{t "hello"}}|{{csrf}}|{{.ID}}{{end}}`)
	renderer, err := view.New(viewDir, nil)
	if err != nil {
		t.Fatalf("view.New: %v", err)
	}
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: 0}, nil)
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	sm := session.New(c, config.SessionConfig{CookieName: "axon_session", TTL: 60, HttpOnly: true, SameSite: "lax", Path: "/"})
	return trans, sm, renderer
}

func TestContextView(t *testing.T) {
	trans, sm, renderer := setupViewTest(t)

	r := newTestRouter(t)
	r.SetI18n(trans)
	r.SetServices(func(ctx *Context) {
		ctx.Set(support.ViewKey, renderer)
		ctx.Set(string(support.SessionKey), sm)
	})
	r.GET("/users/:id", func(ctx *Context) { ctx.String(http.StatusOK, "user") }).Name("user.show")
	r.GET("/home", func(ctx *Context) {
		ctx.SetLang("en")
		sm.From(ctx.Context).Set(csrf.SessionKey, "csrf-token-123")
		ctx.Render("home", map[string]any{"Params": map[string]string{"id": "42"}})
	})
	r.GET("/home-zh", func(ctx *Context) {
		sm.From(ctx.Context).Set(csrf.SessionKey, "tok-zh")
		ctx.Render("home.html", map[string]any{"Params": map[string]string{"id": "7"}})
	})
	r.GET("/bad", func(ctx *Context) { ctx.Render("missing", nil) })
	r.GET("/badurl", func(ctx *Context) {
		sm.From(ctx.Context).Set(csrf.SessionKey, "tok")
		ctx.Render("badurl", nil)
	})

	w := doRequest(t, r, "GET", "/home")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /home = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got, want := w.Body.String(), "<html>Hello|csrf-token-123|/users/42|/app.css</html>"; got != want {
		t.Fatalf("home html = %q, want %q", got, want)
	}

	w = doRequest(t, r, "GET", "/home-zh")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /home-zh = %d %s", w.Code, w.Body.String())
	}
	if got, want := w.Body.String(), "<html>你好|tok-zh|/users/7|/app.css</html>"; got != want {
		t.Fatalf("home-zh html = %q, want %q", got, want)
	}

	// Template error and url error -> 500 ErrInternal envelope. Buffered output
	// ("PRE") written before the error must be discarded.
	for _, path := range []string{"/bad", "/badurl"} {
		w = doRequest(t, r, "GET", path)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("GET %s = %d, want 500", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "PRE") {
			t.Fatalf("GET %s leaked partial output: %q", path, w.Body.String())
		}
		var env struct {
			Code int `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Code != 10000 {
			t.Fatalf("GET %s envelope = %q (%v)", path, w.Body.String(), err)
		}
	}

	// Session-less render: csrf resolves to an empty string without panicking.
	rNoSess := newTestRouter(t)
	rNoSess.SetServices(func(ctx *Context) { ctx.Set(support.ViewKey, renderer) })
	rNoSess.GET("/nose", func(ctx *Context) { ctx.Render("nose", nil) })
	w = doRequest(t, rNoSess, "GET", "/nose")
	if w.Code != http.StatusOK || w.Body.String() != "<html>[]</html>" {
		t.Fatalf("GET /nose = %d %q, want 200 <html>[]</html>", w.Code, w.Body.String())
	}

	// Missing renderer and typed-nil renderer both yield ErrInternal.
	rNoView := newTestRouter(t)
	rNoView.GET("/noview", func(ctx *Context) { ctx.Render("home", nil) })
	if w = doRequest(t, rNoView, "GET", "/noview"); w.Code != http.StatusInternalServerError {
		t.Fatalf("GET /noview = %d, want 500", w.Code)
	}
	rNilView := newTestRouter(t)
	rNilView.SetServices(func(ctx *Context) { ctx.Set(support.ViewKey, (*view.Renderer)(nil)) })
	rNilView.GET("/nilview", func(ctx *Context) { ctx.Render("home", nil) })
	if w = doRequest(t, rNilView, "GET", "/nilview"); w.Code != http.StatusInternalServerError {
		t.Fatalf("GET /nilview = %d, want 500", w.Code)
	}
}

func TestContextViewCSRFRotatesAfterRegenerate(t *testing.T) {
	_, sm, renderer := setupViewTest(t)
	r := newTestRouter(t)
	r.SetServices(func(ctx *Context) {
		ctx.Set(support.ViewKey, renderer)
		ctx.Set(string(support.SessionKey), sm)
	})
	r.GET("/regenerate", func(ctx *Context) {
		s := sm.From(ctx.Context)
		s.Set(csrf.SessionKey, "old-token")
		s.Set(csrf.SessionIDKey, s.ID())
		if err := s.Regenerate(); err != nil {
			ctx.Fail(axonhttp.ErrInternal)
			return
		}
		ctx.Render("nose", nil)
	})
	w := doRequest(t, r, "GET", "/regenerate")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "old-token") {
		t.Fatalf("stale CSRF token rendered after Regenerate: %q", body)
	}
	start := strings.IndexByte(body, '[')
	end := strings.IndexByte(body, ']')
	if start < 0 || end < start || end-start-1 != 64 {
		t.Fatalf("rendered body = %q, want a fresh 64-char token", body)
	}
}

func TestContextViewConcurrent(t *testing.T) {
	trans, sm, renderer := setupViewTest(t)
	r := newTestRouter(t)
	r.SetI18n(trans)
	r.SetServices(func(ctx *Context) {
		ctx.Set(support.ViewKey, renderer)
		ctx.Set(string(support.SessionKey), sm)
	})
	r.GET("/c/:id", func(ctx *Context) {
		id := ctx.Param("id")
		ctx.SetLang(ctx.Query("lang"))
		sm.From(ctx.Context).Set(csrf.SessionKey, ctx.Query("tok"))
		ctx.Render("conc", map[string]any{"ID": id})
	})
	h := r.Handler() // build once before concurrent use

	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := string(rune('a' + i%26))
			lang, wantLang := "en", "Hello"
			if i%2 == 1 {
				lang, wantLang = "zh", "你好"
			}
			tok := "tok-" + id
			req := httptest.NewRequest(http.MethodGet, "/c/"+id+"?lang="+lang+"&tok="+tok, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			want := "<html>" + wantLang + "|" + tok + "|" + id + "</html>"
			if w.Code != http.StatusOK || w.Body.String() != want {
				errs <- &viewMismatch{got: w.Body.String(), want: want, code: w.Code}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

type viewMismatch struct {
	got, want string
	code      int
}

func (e *viewMismatch) Error() string {
	return "status " + http.StatusText(e.code) + ": got " + e.got + " want " + e.want
}
