package routerwire

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// StaticHandler wraps next to serve existing files under dir for GET/HEAD
// (robots, favicon, .well-known, built assets) without registering a gin
// catch-all route (a root catch-all conflicts with every other GET route).
// Missing dir returns next unchanged; directories without index.html fall
// through (no directory listing).
func StaticHandler(next http.Handler, dir string) http.Handler {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return next
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return next
	}
	// Resolve the root itself so symlinked public directories still compare
	// correctly against per-file EvalSymlinks results.
	if realRoot, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = realRoot
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		clean := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		rel := strings.TrimPrefix(clean, "/")
		if rel == "" {
			rel = "index.html"
		}
		full, ok := resolveStaticPath(root, rel)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		if fi, err := os.Stat(full); err == nil {
			if fi.IsDir() {
				if idx, iok := resolveStaticPath(root, path.Join(rel, "index.html")); iok {
					if ifi, ierr := os.Stat(idx); ierr == nil && !ifi.IsDir() {
						http.ServeFile(w, r, idx)
						return
					}
				}
			} else {
				http.ServeFile(w, r, full)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// resolveStaticPath maps a cleaned URL-relative path to a real path under root,
// rejecting traversal and symlinks that resolve outside the root.
func resolveStaticPath(root, rel string) (string, bool) {
	full := filepath.Join(root, filepath.FromSlash(rel))
	if !withinStaticRoot(root, full) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", false
	}
	if !withinStaticRoot(root, real) {
		return "", false
	}
	return real, true
}

func withinStaticRoot(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}
