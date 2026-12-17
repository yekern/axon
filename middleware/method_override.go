package middleware

import (
	"mime"
	nethttp "net/http"
	"strings"
)

const methodOverrideField = "_method"

// MethodOverride returns a pre-routing rewriter that lets HTML forms spoof
// PUT/PATCH/DELETE over a POST. When Request.Method is POST, it parses the
// form body (while the method is still POST, so downstream form fields such as
// _csrf remain readable) and reads `_method` from the query string or form body
// (urlencoded or multipart). Only PUT/PATCH/DELETE are honored; other values
// and methods are ignored.
//
// Register it with Router.UseBeforeRouting so gin matches routes against the
// effective method. The router bounds the request body before this runs.
func MethodOverride() func(*nethttp.Request) {
	return func(req *nethttp.Request) {
		if req == nil || req.Method != nethttp.MethodPost {
			return
		}
		// Parse the form body before any method rewrite: Go's ParseForm only
		// reads urlencoded bodies for POST/PUT/PATCH, so after rewriting to
		// DELETE a later parse would silently drop the form fields.
		parseFormBody(req)
		method := strings.ToUpper(strings.TrimSpace(req.URL.Query().Get(methodOverrideField)))
		if method == "" {
			method = strings.ToUpper(strings.TrimSpace(req.PostForm.Get(methodOverrideField)))
		}
		switch method {
		case nethttp.MethodPut, nethttp.MethodPatch, nethttp.MethodDelete:
			req.Method = method
		}
	}
}

func parseFormBody(req *nethttp.Request) {
	mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil {
		return
	}
	switch mt {
	case "application/x-www-form-urlencoded":
		_ = req.ParseForm()
	case "multipart/form-data":
		if req.MultipartForm == nil {
			// Memory threshold only; the router's MaxBytesReader bounds the
			// total body size before pre-routing handlers run.
			_ = req.ParseMultipartForm(4 << 20)
		}
	}
}
