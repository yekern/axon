package view

import (
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"strings"
)

// Request supplies per-request values for the built-in template functions.
// RenderWith uses it to bind t/url/csrf for one render without shared mutable
// state (the master templates are cloned only when request funcs are bound).
type Request struct {
	Translate func(msgID string, args ...any) string
	URL       func(name string, params map[string]string) (string, error)
	CSRF      func() string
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

func builtinFuncs() template.FuncMap {
	return template.FuncMap{
		"t": func(msgID string, args ...any) string { return msgID },
		"url": func(name string, params ...any) (string, error) {
			return "", fmt.Errorf("view: url %q requires request context", name)
		},
		"csrf":         func() string { return "" },
		"method_field": methodField,
		"asset":        defaultAsset,
	}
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
