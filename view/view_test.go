package view_test

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yekern/axon/view"
)

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRender(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "hello.html", "Hello {{.Name}}!")
	writeFile(t, dir, "named.tmpl", `{{define "greeting"}}Hi {{.}}{{end}}`)

	r, err := view.New(dir, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, "hello.html", map[string]any{"Name": "Axon"}); err != nil {
		t.Fatalf("Render hello.html: %v", err)
	}
	if got := buf.String(); got != "Hello Axon!" {
		t.Fatalf("hello.html = %q", got)
	}
	buf.Reset()
	if err := r.Render(&buf, "hello", map[string]any{"Name": "Axon"}); err != nil {
		t.Fatalf("Render hello: %v", err)
	}
	if got := buf.String(); got != "Hello Axon!" {
		t.Fatalf("hello alias = %q", got)
	}
	buf.Reset()
	if err := r.Render(&buf, "greeting", "Bob"); err != nil {
		t.Fatalf("Render greeting: %v", err)
	}
	if got := buf.String(); got != "Hi Bob" {
		t.Fatalf("greeting = %q", got)
	}
	if err := r.Render(&buf, "missing", nil); err == nil {
		t.Fatal("unknown template should error")
	}
	if err := (&view.Renderer{}).Render(&buf, "x", nil); err == nil {
		t.Fatal("zero-value renderer should error")
	}

	// Construction errors.
	if _, err := view.New(filepath.Join(dir, "missing"), nil); err == nil {
		t.Fatal("missing dir should error")
	}
	if _, err := view.New("", nil); err == nil {
		t.Fatal("empty dir should error")
	}
	if _, err := view.New(filepath.Join(dir, "hello.html"), nil); err == nil {
		t.Fatal("file as dir should error")
	}
	empty := t.TempDir()
	if _, err := view.New(empty, nil); err == nil {
		t.Fatal("dir without templates should error")
	}
	bad := t.TempDir()
	writeFile(t, bad, "bad.html", "{{if}}")
	if _, err := view.New(bad, nil); err == nil {
		t.Fatal("bad template should error")
	}
}

func TestFuncs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "funcs.html",
		`{{t "hello"}}|{{t "greet" "name" "Bob"}}|{{url "user.show" .Params}}|{{url "user.show" "id" 7}}|{{csrf}}|{{method_field "delete"}}|{{method_field "post"}}|{{asset "css/app.css"}}|{{asset "/js/app.js"}}|{{asset "https://cdn.example/x.js"}}`)
	writeFile(t, dir, "plain.html", `{{t "hello"}}|{{csrf}}|{{asset "x.css"}}`)
	writeFile(t, dir, "needsurl.html", `{{url "user.show" .}}`)
	writeFile(t, dir, "escape.html", `{{t "html"}}|{{.Name}}`)
	r, err := view.New(dir, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := &view.Request{
		Translate: func(msgID string, args ...any) string {
			if msgID == "hello" {
				return "你好"
			}
			if len(args) == 2 && args[0] == "name" {
				return fmt.Sprintf("hi %v", args[1])
			}
			return msgID
		},
		URL: func(name string, params map[string]string) (string, error) {
			if name != "user.show" {
				return "", fmt.Errorf("unknown route %q", name)
			}
			return "/users/" + params["id"], nil
		},
		CSRF: func() string { return "tok-123" },
	}
	var buf bytes.Buffer
	if err := r.RenderWith(&buf, "funcs.html", map[string]any{
		"Params": map[string]string{"id": "42"},
	}, req); err != nil {
		t.Fatalf("RenderWith: %v", err)
	}
	want := `你好|hi Bob|/users/42|/users/7|tok-123|<input type="hidden" name="_method" value="DELETE">||/css/app.css|/js/app.js|https://cdn.example/x.js`
	if got := buf.String(); got != want {
		t.Fatalf("funcs output =\n%q\nwant\n%q", got, want)
	}

	// Without a Request, t falls back to the msgID, csrf is empty, asset works,
	// and url errors because no route generator is bound.
	buf.Reset()
	if err := r.Render(&buf, "plain.html", nil); err != nil {
		t.Fatalf("plain Render: %v", err)
	}
	if got := buf.String(); got != "hello||/x.css" {
		t.Fatalf("plain output = %q", got)
	}
	buf.Reset()
	if err := r.Render(&buf, "needsurl.html", nil); err == nil {
		t.Fatal("url without request should error")
	}
	// html/template autoescaping applies to translated and data values.
	buf.Reset()
	if err := r.RenderWith(&buf, "escape.html", map[string]any{"Name": "<script>"}, &view.Request{
		Translate: func(string, ...any) string { return "<b>" },
	}); err != nil {
		t.Fatalf("escape render: %v", err)
	}
	if got := buf.String(); got != "&lt;b&gt;|&lt;script&gt;" {
		t.Fatalf("escaping output = %q", got)
	}

	// Caller funcs override built-ins and add custom functions.
	dir2 := t.TempDir()
	writeFile(t, dir2, "custom.html", `{{asset "a.js"}}|{{hello}}`)
	r3, err := view.New(dir2, template.FuncMap{
		"asset": func(p string) string { return "/vite/" + p },
		"hello": func() string { return "custom" },
	})
	if err != nil {
		t.Fatalf("New custom: %v", err)
	}
	buf.Reset()
	if err := r3.Render(&buf, "custom.html", nil); err != nil {
		t.Fatalf("Render custom: %v", err)
	}
	if got := buf.String(); got != "/vite/a.js|custom" {
		t.Fatalf("custom output = %q", got)
	}
}

func TestLayout(t *testing.T) {
	dir := t.TempDir()
	// The layout uses {{block "content" .}} (which defines a default content
	// template) - it must still be classified as shared layout, not a page.
	writeFile(t, dir, "layout.html", `{{define "base"}}<title>{{block "title" .}}Default{{end}}</title><main>{{block "content" .}}DefaultContent{{end}}</main>{{end}}`)
	writeFile(t, dir, "home.html", `{{define "title"}}HomeTitle{{end}}{{define "content"}}HomeBody {{.Name}}{{end}}`)
	writeFile(t, dir, "about.html", `{{define "content"}}AboutBody{{end}}`)
	writeFile(t, dir, "plain.html", `Raw {{.}}`)
	writeFile(t, dir, "sub/nested.html", `{{define "content"}}Nested{{end}}
`)

	r, err := view.New(dir, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cases := []struct {
		name string
		data any
		want string
	}{
		{"home", map[string]any{"Name": "Axon"}, `<title>HomeTitle</title><main>HomeBody Axon</main>`},
		{"home.html", map[string]any{"Name": "Axon"}, `<title>HomeTitle</title><main>HomeBody Axon</main>`},
		{"about", nil, `<title>Default</title><main>AboutBody</main>`},
		{"about.html", nil, `<title>Default</title><main>AboutBody</main>`},
		{"plain.html", "X", `Raw X`},
		{"plain", "X", `Raw X`},
		{"sub/nested.html", nil, `<title>Default</title><main>Nested</main>`},
		{"sub/nested", nil, `<title>Default</title><main>Nested</main>`},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		if err := r.Render(&buf, tc.name, tc.data); err != nil {
			t.Fatalf("Render %s: %v", tc.name, err)
		}
		if got := buf.String(); got != tc.want {
			t.Fatalf("Render %s = %q, want %q", tc.name, got, tc.want)
		}
	}

	// A content-only page with no layout and a trailing newline must render
	// the content definition (not a blank root template).
	bareDir := t.TempDir()
	writeFile(t, bareDir, "bare.html", "{{define \"content\"}}Bare{{end}}\n")
	bare, err := view.New(bareDir, nil)
	if err != nil {
		t.Fatalf("New bare: %v", err)
	}
	var bareBuf bytes.Buffer
	if err := bare.Render(&bareBuf, "bare", nil); err != nil {
		t.Fatalf("Render bare: %v", err)
	}
	if got := bareBuf.String(); got != "Bare" {
		t.Fatalf("bare content = %q, want Bare", got)
	}
}

type fakeTagger struct{ got []string }

func (f *fakeTagger) Tags(entries ...string) template.HTML {
	f.got = append([]string(nil), entries...)
	return template.HTML(`<script type="module" src="/built/` + entries[0] + `"></script>`)
}

func TestRenderViteFuncs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "vite.html", `{{asset "resources/js/app.js"}}`)
	tagger := &fakeTagger{}
	r, err := view.New(dir, view.ViteFuncs(tagger))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, "vite.html", nil); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if got := buf.String(); got != `<script type="module" src="/built/resources/js/app.js"></script>` {
		t.Fatalf("vite asset output = %q", got)
	}
	if len(tagger.got) != 1 || tagger.got[0] != "resources/js/app.js" {
		t.Fatalf("tagger entries = %v", tagger.got)
	}
	if view.ViteFuncs(nil) != nil {
		t.Fatal("ViteFuncs(nil) should be nil")
	}
	var typedNil *fakeTagger
	if view.ViteFuncs(typedNil) != nil {
		t.Fatal("ViteFuncs(typed-nil) should be nil")
	}
	// Typed-nil tagger keeps the static asset() fallback.
	dir2 := t.TempDir()
	writeFile(t, dir2, "static.html", `{{asset "css/app.css"}}`)
	r2, err := view.New(dir2, view.ViteFuncs(typedNil))
	if err != nil {
		t.Fatalf("New static: %v", err)
	}
	buf.Reset()
	if err := r2.Render(&buf, "static.html", nil); err != nil {
		t.Fatalf("Render static: %v", err)
	}
	if buf.String() != "/css/app.css" {
		t.Fatalf("static fallback = %q", buf.String())
	}
}

func TestRenderURLParams(t *testing.T) {
	req := &view.Request{URL: func(name string, params map[string]string) (string, error) {
		if name == "home" {
			return "/home", nil
		}
		if id := params["id"]; id != "" {
			return "/users/" + id, nil
		}
		return "/users", nil
	}}
	cases := []struct {
		name    string
		tpl     string
		data    any
		want    string
		wantErr bool
	}{
		{"map-string", `{{url "user.show" .Params}}`, map[string]any{"Params": map[string]string{"id": "42"}}, "/users/42", false},
		{"map-any", `{{url "user.show" .Params}}`, map[string]any{"Params": map[string]any{"id": 7}}, "/users/7", false},
		{"map-any-nil", `{{url "user.show" .Params}}`, map[string]any{"Params": map[string]any{"id": nil}}, "", true},
		{"pairs", `{{url "user.show" "id" 9}}`, nil, "/users/9", false},
		{"pair-nil", `{{url "user.show" "id" .ID}}`, map[string]any{"ID": nil}, "", true},
		{"single-nil", `{{url "home" .}}`, nil, "/home", false},
		{"bad-key", `{{url "user.show" 1 "x"}}`, nil, "", true},
		{"odd-args", `{{url "user.show" "id"}}`, nil, "", true},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		writeFile(t, dir, "u.html", tc.tpl)
		r, err := view.New(dir, nil)
		if err != nil {
			t.Fatalf("%s New: %v", tc.name, err)
		}
		var buf bytes.Buffer
		err = r.RenderWith(&buf, "u.html", tc.data, req)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := buf.String(); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestRenderAliasErrors(t *testing.T) {
	// Two shared files trimming to the same alias must fail deterministically.
	dir := t.TempDir()
	writeFile(t, dir, "home.html", `A`)
	writeFile(t, dir, "home.tmpl", `B`)
	if _, err := view.New(dir, nil); err == nil || !strings.Contains(err.Error(), "collides") {
		t.Fatalf("alias collision error = %v", err)
	}

	// Duplicate named templates across shared files must error.
	dir2 := t.TempDir()
	writeFile(t, dir2, "a.html", `{{define "dup"}}1{{end}}`)
	writeFile(t, dir2, "b.html", `{{define "dup"}}2{{end}}`)
	if _, err := view.New(dir2, nil); err == nil || !strings.Contains(err.Error(), "defined in both") {
		t.Fatalf("duplicate define error = %v", err)
	}

	// A dotted named template does not synthesize a trimmed phantom alias.
	dir3 := t.TempDir()
	writeFile(t, dir3, "defs.html", `{{define "pages.home"}}Home{{end}}`)
	r, err := view.New(dir3, nil)
	if err != nil {
		t.Fatalf("New defs: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, "pages.home", nil); err != nil || buf.String() != "Home" {
		t.Fatalf("Render pages.home = %q, %v", buf.String(), err)
	}
	if err := r.Render(&buf, "pages", nil); err == nil {
		t.Fatal("phantom alias pages should not exist")
	}
}

func TestRenderNested(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "inner.html", `Inner {{.}}`)
	writeFile(t, dir, "outer.html", `A{{nested}}B`)
	var r *view.Renderer
	funcs := template.FuncMap{
		"nested": func() template.HTML {
			var b bytes.Buffer
			if err := r.Render(&b, "inner.html", "X"); err != nil {
				return template.HTML("ERR:" + err.Error())
			}
			return template.HTML(b.String())
		},
	}
	var err error
	r, err = view.New(dir, funcs)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	done := make(chan string, 1)
	go func() {
		var b bytes.Buffer
		if err := r.RenderWith(&b, "outer.html", nil, &view.Request{
			CSRF: func() string { return "tok" },
		}); err != nil {
			done <- "ERR:" + err.Error()
			return
		}
		done <- b.String()
	}()
	select {
	case got := <-done:
		if got != "AInner XB" {
			t.Fatalf("nested render = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nested Render deadlocked")
	}
}

func TestRenderConcurrent(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "page.html", `{{define "content"}}{{t "hello"}}|{{csrf}}|{{url "user.show" "id" .ID}}{{end}}`)
	r, err := view.New(dir, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprint(i)
			req := &view.Request{
				Translate: func(string, ...any) string { return fmt.Sprintf("T%d", i) },
				CSRF:      func() string { return fmt.Sprintf("C%d", i) },
				URL: func(name string, params map[string]string) (string, error) {
					return fmt.Sprintf("/%s/%s", name, params["id"]), nil
				},
			}
			var b bytes.Buffer
			if err := r.RenderWith(&b, "page", map[string]any{"ID": id}, req); err != nil {
				errs <- err
				return
			}
			want := fmt.Sprintf("T%d|C%d|/user.show/%s", i, i, id)
			if got := b.String(); got != want {
				errs <- fmt.Errorf("goroutine %d: got %q want %q", i, got, want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestRenderSymlink(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "hello.html", `Hi {{.}}`)
	link := filepath.Join(t.TempDir(), "views-link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	r, err := view.New(link, nil)
	if err != nil {
		t.Fatalf("New symlink: %v", err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, "hello.html", "X"); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if buf.String() != "Hi X" {
		t.Fatalf("symlink render = %q", buf.String())
	}
}
