package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
)

func TestSessionInFlightRequestDoesNotResurrectRotatedCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mgr := newSessionManager(t)
	r := router.NewRouter("")
	r.Use(middleware.Session(mgr))

	started := make(chan struct{})
	release := make(chan struct{})
	r.GET("/set", func(c *router.Context) {
		s := c.Session()
		s.Set("user", "alice")
		c.String(http.StatusOK, s.ID())
	})
	r.GET("/slow", func(c *router.Context) {
		s := c.Session()
		close(started)
		<-release
		c.String(http.StatusOK, s.ID())
	})
	r.GET("/rotate", func(c *router.Context) {
		s := c.Session()
		if err := s.Regenerate(); err != nil {
			c.Fail(nil)
			return
		}
		c.String(http.StatusOK, s.ID())
	})
	r.GET("/get", func(c *router.Context) {
		s := c.Session()
		v, _ := s.Get("user")
		user, _ := v.(string)
		c.String(http.StatusOK, user)
	})

	ts := httptest.NewServer(r.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/set")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var oldCookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == "axon_session" {
			oldCookie = ck
		}
	}
	if oldCookie == nil {
		t.Fatal("initial request did not set session cookie")
	}

	// Request B loads the old session and pauses before writing its response.
	slowDone := make(chan *http.Response, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/slow", nil)
		req.AddCookie(oldCookie)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			slowDone <- res
		} else {
			slowDone <- nil
		}
	}()
	<-started

	// Request A rotates the session while B is in flight.
	reqA, _ := http.NewRequest(http.MethodGet, ts.URL+"/rotate", nil)
	reqA.AddCookie(oldCookie)
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	respA.Body.Close()
	var newCookie *http.Cookie
	for _, ck := range respA.Cookies() {
		if ck.Name == "axon_session" {
			newCookie = ck
		}
	}
	if newCookie == nil || newCookie.Value == oldCookie.Value {
		t.Fatalf("rotate response cookie = %+v, want new id", newCookie)
	}

	close(release)
	respB := <-slowDone
	if respB == nil {
		t.Fatal("slow request failed")
	}
	respB.Body.Close()
	for _, ck := range respB.Cookies() {
		if ck.Name == "axon_session" && ck.Value == oldCookie.Value {
			t.Fatalf("in-flight response re-set stale session cookie: %v", respB.Cookies())
		}
		if ck.Name == "axon_session" && ck.Value == "" && !strings.Contains(oldCookie.Value, ck.Value) {
			// A deletion for the old cookie would also clobber the rotated one.
			t.Fatalf("in-flight response emitted clearing cookie: %v", respB.Cookies())
		}
	}

	// The rotated cookie still carries the session data.
	reqGet, _ := http.NewRequest(http.MethodGet, ts.URL+"/get", nil)
	reqGet.AddCookie(newCookie)
	respGet, err := http.DefaultClient.Do(reqGet)
	if err != nil {
		t.Fatal(err)
	}
	defer respGet.Body.Close()
	buf := make([]byte, 16)
	n, _ := respGet.Body.Read(buf)
	if string(buf[:n]) != "alice" {
		t.Fatalf("rotated session lost data: %q", buf[:n])
	}
}
