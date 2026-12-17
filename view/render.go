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
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	textparse "text/template/parse"
)

// Request supplies per-request values for the built-in template functions.
// RenderWith uses it to bind t/url/csrf for one render without shared mutable
// state (the master templates are cloned only when request funcs are bound).
type Request struct {
	Translate func(msgID string, args ...any) string
	URL       func(name string, params map[string]string) (string, error)
	CSRF      func() string
}

type entry struct {
	tpl  *template.Template
	name string
}

// AssetTagger is the Vite asset-pipeline surface delegated to by the asset()
// template function when Vite is enabled (vite.md).
type AssetTagger interface {
	Tags(entries ...string) template.HTML
}

// ViteFuncs returns the template funcs map that makes asset() delegate to
// tagger (a *vite.Vite when enabled). A nil tagger yields nil so view.New
// keeps the static-path default.
func ViteFuncs(tagger AssetTagger) template.FuncMap {
	if isNilTagger(tagger) {
		return nil
	}
	return template.FuncMap{
		"asset": func(entries ...string) template.HTML { return tagger.Tags(entries...) },
	}
}

// isNilTagger reports whether tagger is nil, including a typed-nil pointer
// stored in the interface (matches the repo's typed-nil handling elsewhere).
func isNilTagger(tagger any) bool {
	if tagger == nil {
		return true
	}
	rv := reflect.ValueOf(tagger)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

type tplFile struct {
	rel     string
	content string
}

type probedFile struct {
	tplFile
	defined []string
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

// New loads every *.html and *.tmpl file under dir. Files defining "base" are
// shared layouts/partials; files defining "content" without "base" are
// isolated pages combined with the shared layouts, so multiple pages can each
// define "content" without overwriting each other. funcs augment/override the
// built-in t/url/csrf/method_field/asset functions.
func New(dir string, funcs template.FuncMap) (*Renderer, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("view: template dir is required")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("view: template dir %q: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("view: template dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("view: template dir %q is not a directory", dir)
	}

	builtins := template.FuncMap{
		"t": func(msgID string, args ...any) string { return msgID },
		"url": func(name string, params ...any) (string, error) {
			return "", fmt.Errorf("view: url %q requires request context", name)
		},
		"csrf":         func() string { return "" },
		"method_field": methodField,
		"asset":        defaultAsset,
	}
	merged := make(template.FuncMap, len(builtins)+len(funcs))
	for k, v := range builtins {
		merged[k] = v
	}
	overrides := make(map[string]bool)
	for k, v := range funcs {
		if v == nil {
			return nil, fmt.Errorf("view: template func %q is nil", k)
		}
		merged[k] = v
		if _, isBuiltin := builtins[k]; isBuiltin {
			overrides[k] = true
		}
	}

	var files []tplFile
	err = filepath.WalkDir(resolved, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(d.Name())) {
		case ".html", ".tmpl":
		default:
			return nil
		}
		rel, err := filepath.Rel(resolved, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, tplFile{rel: filepath.ToSlash(rel), content: string(data)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("view: walk %q: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("view: no templates found in %q", dir)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	var pageFiles, sharedFiles []probedFile
	for _, f := range files {
		probe := template.New(f.rel).Funcs(merged)
		if _, err := probe.Parse(f.content); err != nil {
			return nil, fmt.Errorf("view: parse %s: %w", f.rel, err)
		}
		hasBase := probe.Lookup("base") != nil
		hasContent := probe.Lookup("content") != nil
		var defined []string
		for _, t := range probe.Templates() {
			if t.Name() == f.rel {
				continue
			}
			defined = append(defined, t.Name())
		}
		sort.Strings(defined)
		pf := probedFile{tplFile: f, defined: defined}
		if hasContent && !hasBase {
			pageFiles = append(pageFiles, pf)
		} else {
			sharedFiles = append(sharedFiles, pf)
		}
	}

	// Detect duplicate named templates across shared files (pages are parsed
	// into their own clones and may intentionally override layout blocks).
	sharedDef := make(map[string]string)
	for _, pf := range sharedFiles {
		for _, name := range pf.defined {
			if prev, ok := sharedDef[name]; ok {
				return nil, fmt.Errorf("view: template %q defined in both %s and %s", name, prev, pf.rel)
			}
			sharedDef[name] = pf.rel
		}
	}

	shared := template.New("__view_root__").Funcs(merged)
	for _, pf := range sharedFiles {
		if _, err := shared.New(pf.rel).Parse(pf.content); err != nil {
			return nil, fmt.Errorf("view: parse %s: %w", pf.rel, err)
		}
	}

	r := &Renderer{
		tpl:       shared,
		funcs:     merged,
		entries:   make(map[string]entry),
		overrides: overrides,
	}
	addAlias := func(alias string, e entry) error {
		if alias == "" {
			return nil
		}
		if _, exists := r.entries[alias]; exists {
			return fmt.Errorf("view: template alias %q collides", alias)
		}
		r.entries[alias] = e
		return nil
	}

	// File templates with real bodies get exact + extension-less aliases.
	// Layout/partial files whose root tree is empty do not create blank aliases.
	for _, pf := range sharedFiles {
		t := shared.Lookup(pf.rel)
		if t == nil || t.Tree == nil || textparse.IsEmptyTree(t.Tree.Root) {
			continue
		}
		e := entry{tpl: shared, name: pf.rel}
		if err := addAlias(pf.rel, e); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSuffix(pf.rel, filepath.Ext(pf.rel)); trimmed != pf.rel {
			if err := addAlias(trimmed, e); err != nil {
				return nil, err
			}
		}
	}
	// Named templates defined in shared files are addressable by their exact
	// name (no extension trimming, so "pages.home" never claims "pages").
	defNames := make([]string, 0, len(sharedDef))
	for name := range sharedDef {
		defNames = append(defNames, name)
	}
	sort.Strings(defNames)
	for _, name := range defNames {
		t := shared.Lookup(name)
		if t == nil || t.Tree == nil || textparse.IsEmptyTree(t.Tree.Root) {
			continue
		}
		if err := addAlias(name, entry{tpl: shared, name: name}); err != nil {
			return nil, err
		}
	}

	for _, pf := range pageFiles {
		set, err := shared.Clone()
		if err != nil {
			return nil, fmt.Errorf("view: clone templates for %s: %w", pf.rel, err)
		}
		if _, err := set.New(pf.rel).Parse(pf.content); err != nil {
			return nil, fmt.Errorf("view: parse %s: %w", pf.rel, err)
		}
		target := "content"
		if set.Lookup("base") != nil {
			target = "base"
		}
		e := entry{tpl: set, name: target}
		if err := addAlias(pf.rel, e); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSuffix(pf.rel, filepath.Ext(pf.rel)); trimmed != pf.rel {
			if err := addAlias(trimmed, e); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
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

// parseURLParams accepts a map[string]string, map[string]any, or alternating
// key/value pairs (strings or fmt.Stringer/printable values). Nil values are
// rejected so templates cannot silently render "<nil>" into a URL.
func parseURLParams(args []any) (map[string]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	if len(args) == 1 {
		switch v := args[0].(type) {
		case nil:
			return nil, nil
		case map[string]string:
			return v, nil
		case map[string]any:
			m := make(map[string]string, len(v))
			for k, val := range v {
				if val == nil {
					return nil, fmt.Errorf("view: url param %q is nil", k)
				}
				m[k] = urlParamString(val)
			}
			return m, nil
		default:
			return nil, fmt.Errorf("view: url params must be a map, got %T", args[0])
		}
	}
	if len(args)%2 != 0 {
		return nil, errors.New("view: url params must be key/value pairs")
	}
	m := make(map[string]string, len(args)/2)
	for i := 0; i < len(args); i += 2 {
		key, ok := args[i].(string)
		if !ok {
			return nil, fmt.Errorf("view: url param key must be a string, got %T", args[i])
		}
		if args[i+1] == nil {
			return nil, fmt.Errorf("view: url param %q is nil", key)
		}
		m[key] = urlParamString(args[i+1])
	}
	return m, nil
}

func urlParamString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if s, ok := v.(fmt.Stringer); ok {
		return s.String()
	}
	return fmt.Sprint(v)
}

func methodField(method string) template.HTML {
	m := strings.ToUpper(strings.TrimSpace(method))
	switch m {
	case "PUT", "PATCH", "DELETE":
	default:
		return ""
	}
	return template.HTML(`<input type="hidden" name="_method" value="` + m + `">`)
}

func defaultAsset(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") || strings.HasPrefix(p, "//") {
		return p
	}
	return "/" + strings.TrimLeft(p, "/")
}
