package middleware

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	nethttp "net/http"
	"net/url"
	"strings"
)

const methodOverrideField = "_method"

// maxMethodOverrideBody bounds pre-routing form inspection when the router has
// no configured body limit. Larger bodies are left untouched (streamed through
// a replay reader) and are never parsed or spooled by MethodOverride.
const maxMethodOverrideBody = 1 << 20

// MethodOverride returns a pre-routing rewriter that lets HTML forms spoof
// PUT/PATCH/DELETE over a POST. It checks the query string first; only when the
// query has no override does it inspect a bounded urlencoded/multipart body.
// The original req.Body and req.GetBody are restored after inspection so
// unmodified requests keep byte-for-byte body semantics; multipart bodies are
// inspected in memory and never passed to ParseMultipartForm here (no disk
// spooling before auth/rate limiting).
//
// Register it with Router.UseBeforeRouting so gin matches routes against the
// effective method. The router bounds the request body before this runs.
func MethodOverride() func(*nethttp.Request) {
	return func(req *nethttp.Request) {
		if req == nil || req.Method != nethttp.MethodPost || req.URL == nil {
			return
		}
		queryMethod := normalizeOverrideMethod(req.URL.Query().Get(methodOverrideField))
		if queryMethod != "" {
			if isOverrideMethod(queryMethod) {
				// Query overrides DELETE/PUT/PATCH; keep urlencoded fields
				// readable after the method rewrite (Go's ParseForm ignores
				// bodies for DELETE, and CSRF reads _csrf from PostForm).
				if mt, _ := parseFormContentType(req); mt == "application/x-www-form-urlencoded" {
					if data, ok := readBoundedBody(req); ok {
						if vals, err := url.ParseQuery(string(data)); err == nil {
							applyURLForm(req, vals)
						}
					}
				}
				req.Method = queryMethod
			}
			// A non-empty invalid query value takes precedence over the body
			// and must not trigger body parsing.
			return
		}

		mt, params := parseFormContentType(req)
		switch mt {
		case "application/x-www-form-urlencoded":
			data, ok := readBoundedBody(req)
			if !ok {
				return
			}
			vals, err := url.ParseQuery(string(data))
			if err != nil {
				return
			}
			method := normalizeOverrideMethod(vals.Get(methodOverrideField))
			if !isOverrideMethod(method) {
				return
			}
			applyURLForm(req, vals)
			req.Method = method
		case "multipart/form-data":
			data, ok := readBoundedBody(req)
			if !ok {
				return
			}
			method := normalizeOverrideMethod(multipartOverrideMethod(data, params["boundary"]))
			if isOverrideMethod(method) {
				req.Method = method
			}
		}
	}
}

func normalizeOverrideMethod(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

func isOverrideMethod(m string) bool {
	switch m {
	case nethttp.MethodPut, nethttp.MethodPatch, nethttp.MethodDelete:
		return true
	default:
		return false
	}
}

func parseFormContentType(req *nethttp.Request) (string, map[string]string) {
	mt, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil {
		return "", nil
	}
	return mt, params
}

func applyURLForm(req *nethttp.Request, vals url.Values) {
	req.PostForm = vals
	if req.Form == nil {
		// PostForm is already populated, so ParseForm copies it and the query
		// string without re-reading the restored body.
		_ = req.ParseForm()
	}
}

// readBoundedBody reads at most maxMethodOverrideBody bytes and replaces
// req.Body/GetBody with a replayable byte reader. Oversized or unreadable
// bodies are restored as prefix+remaining reader (GetBody left untouched) and
// reported as false so the caller skips method inspection/parsing.
func readBoundedBody(req *nethttp.Request) ([]byte, bool) {
	if req.Body == nil {
		return nil, false
	}
	orig := req.Body
	data, err := io.ReadAll(io.LimitReader(orig, maxMethodOverrideBody+1))
	if err != nil || len(data) > maxMethodOverrideBody {
		req.Body = &replayReadCloser{
			Reader: io.MultiReader(bytes.NewReader(data), orig),
			Closer: orig,
		}
		return nil, false
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	return data, true
}

type replayReadCloser struct {
	io.Reader
	io.Closer
}

// multipartOverrideMethod scans multipart fields in memory without calling
// ParseMultipartForm, so file parts cannot create temporary files during
// pre-routing. Only the first _method field is inspected.
func multipartOverrideMethod(data []byte, boundary string) string {
	if boundary == "" {
		return ""
	}
	mr := multipart.NewReader(bytes.NewReader(data), boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			return ""
		}
		if part.FormName() == methodOverrideField {
			val, err := io.ReadAll(io.LimitReader(part, 64))
			_ = part.Close()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(val))
		}
		_, _ = io.Copy(io.Discard, part)
		_ = part.Close()
	}
}
