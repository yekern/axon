package routerwire

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon"
	"github.com/yekern/axon/router"
)

func TestStaticHandlerServesFilesAndFallsBack(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("robots"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		_, _ = w.Write([]byte("next"))
	})
	h := StaticHandler(next, dir)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if w.Code != http.StatusOK || w.Body.String() != "robots" {
		t.Fatalf("static response = %d %q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/robots.txt", nil))
	if w.Code != http.StatusOK || w.Body.String() != "next" || nextCalls != 1 {
		t.Fatalf("fallback response = %d %q calls=%d", w.Code, w.Body.String(), nextCalls)
	}
}

func TestValidateRoutesDetectsDuplicatePathAndName(t *testing.T) {
	app := axon.NewApplication("routes-test", "0.0.0")
	r := router.NewRouter("")
	app.SetRouter(r)
	r.GET("/dup", func(*router.Context) {}).Name("same")
	r.GET("/dup", func(*router.Context) {}).Name("other")
	if err := ValidateRoutes(app); err == nil || !strings.Contains(err.Error(), "duplicate route") {
		t.Fatalf("duplicate path err = %v", err)
	}
	r2 := router.NewRouter("")
	app.SetRouter(r2)
	r2.GET("/a", func(*router.Context) {}).Name("dup")
	r2.GET("/b", func(*router.Context) {}).Name("dup")
	if err := ValidateRoutes(app); err == nil || !strings.Contains(err.Error(), "duplicate route name") {
		t.Fatalf("duplicate name err = %v", err)
	}
}
