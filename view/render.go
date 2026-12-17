// Package view provides a thin layer over html/template: centralized template
// loading, {{define "base"}}/{{define "content"}} layout composition, the
// framework template functions (t/url/csrf/method_field/asset) and a renderer
// that router.Context.Render can drive per request - view.md.
package view

import (
	"errors"
	"fmt"
	"html/template"
	"io"
)

type entry struct {
	tpl  *template.Template
	name string
}

// Renderer holds the parsed template sets. Master templates are parsed once in
// New and only read during Render; per-request function bindings execute on a
// clone, so concurrent renders are independent and nested renders do not
// deadlock.
type Renderer struct {
	tpl       *template.Template
	funcs     template.FuncMap
	entries   map[string]entry
	overrides map[string]bool // names supplied by caller funcs (not rebound per request)
}

// Render executes the named template with data (no per-request bindings).
func (r *Renderer) Render(w io.Writer, name string, data any) error {
	return r.RenderWith(w, name, data, nil)
}

// RenderWith executes the named template while binding t/url/csrf to req.
// When request bindings are present the template set is cloned and its funcs
// overridden on the clone, so concurrent and nested renders never share
// mutable render state.
func (r *Renderer) RenderWith(w io.Writer, name string, data any, req *Request) error {
	if r == nil {
		return errors.New("view: nil renderer")
	}
	e, ok := r.entries[name]
	if !ok {
		return fmt.Errorf("view: template %q not found", name)
	}
	// Always clone from the never-executed master: html/template forbids
	// Clone after Execute, and per-render clones keep concurrent/nested renders
	// isolated with no renderer-wide lock.
	set, err := e.tpl.Clone()
	if err != nil {
		return fmt.Errorf("view: clone template %q: %w", name, err)
	}
	if overrides := r.requestFuncs(req); len(overrides) > 0 {
		set.Funcs(overrides)
	}
	if set.Lookup(e.name) == nil {
		return fmt.Errorf("view: template %q not found", name)
	}
	if err := set.ExecuteTemplate(w, e.name, data); err != nil {
		return fmt.Errorf("view: render %q: %w", name, err)
	}
	return nil
}

// requestFuncs builds per-render t/url/csrf overrides unless the caller
// provided its own implementation in New's funcs map.
func (r *Renderer) requestFuncs(req *Request) template.FuncMap {
	if req == nil {
		return nil
	}
	var m template.FuncMap
	set := func(k string, v any) {
		if m == nil {
			m = make(template.FuncMap, 3)
		}
		m[k] = v
	}
	if !r.overrides["t"] && req.Translate != nil {
		tr := req.Translate
		set("t", func(msgID string, args ...any) string { return tr(msgID, args...) })
	}
	if !r.overrides["url"] && req.URL != nil {
		u := req.URL
		set("url", func(name string, params ...any) (string, error) {
			pm, err := parseURLParams(params)
			if err != nil {
				return "", err
			}
			return u(name, pm)
		})
	}
	if !r.overrides["csrf"] && req.CSRF != nil {
		csrfFn := req.CSRF
		set("csrf", func() string { return csrfFn() })
	}
	return m
}
