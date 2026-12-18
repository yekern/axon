package httpclient_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/yekern/axon/httpclient"
)

type rawPayloadReader struct {
	data []byte
	off  int
}

func (r *rawPayloadReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// pauseRoundTripper pauses request A before the inner request state transport
// consumes its state. This lets a test issue B with a guessed internal header
// while A's state is still pending.
type pauseRoundTripper struct {
	base      http.RoundTripper
	pausePath string
	entered   chan string
	release   <-chan struct{}
}

func (t *pauseRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == t.pausePath {
		select {
		case t.entered <- req.Header.Get("X-Axon-Internal-Request-State"):
		default:
		}
		<-t.release
	}
	return t.base.RoundTrip(req)
}

func (t *pauseRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type cloneRoundTripper struct {
	base http.RoundTripper
}

func (t cloneRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.base.RoundTrip(req.Clone(req.Context()))
}

func (t cloneRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func TestRetryConditionPreSendErrorDoesNotPanic(t *testing.T) {
	cfg := fastConfig()
	cfg.Retry = 1
	cfg.RetryWait = "1ms"
	cfg.RetryMaxWait = "2ms"
	c := httpclient.New(cfg, nil)

	condition := func(r *resty.Response, err error) bool {
		return err != nil || (r != nil && r.StatusCode() >= http.StatusInternalServerError)
	}
	cases := []struct {
		name string
		run  func(*httpclient.Client) (*resty.Response, error)
	}{
		{
			name: "invalid url",
			run: func(c *httpclient.Client) (*resty.Response, error) {
				return c.R(context.Background()).AddRetryCondition(condition).Post("://bad")
			},
		},
		{
			name: "unsupported body type",
			run: func(c *httpclient.Client) (*resty.Response, error) {
				return c.R(context.Background()).
					AddRetryCondition(condition).
					SetBody(make(chan int)).
					Post("http://127.0.0.1:1/body")
			},
		},
		{
			name: "multipart reader error",
			run: func(c *httpclient.Client) (*resty.Response, error) {
				return c.R(context.Background()).
					AddRetryCondition(condition).
					SetFileReader("file", "upload.txt", failingReader{}).
					Post("http://127.0.0.1:1/upload")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						t.Fatalf("pre-send error with retry condition panicked: %v", rec)
					}
				}()
				_, err = tc.run(c)
			}()
			if err == nil {
				t.Fatal("expected pre-send error")
			}
		})
	}
}

func TestRequestStateCannotBeHijackedByHeader(t *testing.T) {
	type seenRequest struct {
		path, body, internal string
	}
	seenCh := make(chan seenRequest, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seenCh <- seenRequest{
			path:     r.URL.Path,
			body:     string(b),
			internal: r.Header.Get("X-Axon-Internal-Request-State"),
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil)
	entered := make(chan string, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	c.HTTPClient().Transport = &pauseRoundTripper{
		base:      c.HTTPClient().Transport,
		pausePath: "/a",
		entered:   entered,
		release:   release,
	}

	type errResult struct{ err error }
	aDone := make(chan error, 1)
	go func() {
		resp, err := c.R(context.Background()).
			SetBody(&rawPayloadReader{data: []byte("SECRET-FROM-A")}).
			Post(srv.URL + "/a")
		if err == nil && (resp == nil || resp.StatusCode() != http.StatusOK) {
			err = fmt.Errorf("unexpected A response: %v", resp)
		}
		aDone <- err
	}()

	var token string
	select {
	case token = <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("request A did not reach the transport")
	}
	if token != "" {
		t.Fatalf("client generated internal state header %q", token)
	}

	respB, errB := c.R(context.Background()).
		SetHeader("X-Axon-Internal-Request-State", "axon-1").
		SetBody("B-PAYLOAD").
		Post(srv.URL + "/b")
	if errB != nil || respB == nil || respB.StatusCode() != http.StatusOK {
		t.Fatalf("request B failed: resp=%v err=%v", respB, errB)
	}
	unblock()
	select {
	case err := <-aDone:
		if err != nil {
			t.Fatalf("request A failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("request A did not finish")
	}

	got := map[string]string{}
	for i := range 2 {
		select {
		case rec := <-seenCh:
			got[rec.path] = rec.body
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for server request %d", i+1)
		}
	}
	if got["/a"] != "SECRET-FROM-A" {
		t.Fatalf("/a body = %q, want SECRET-FROM-A", got["/a"])
	}
	if got["/b"] != "B-PAYLOAD" {
		t.Fatalf("/b body = %q, want B-PAYLOAD", got["/b"])
	}
}

func TestStreamingRedirectWorksWithClonedTransport(t *testing.T) {
	startBodyCh := make(chan string, 1)
	var finalHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			b, _ := io.ReadAll(r.Body)
			startBodyCh <- string(b)
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			finalHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil) // Retry=0 streaming path
	c.HTTPClient().Transport = cloneRoundTripper{base: c.HTTPClient().Transport}

	resp, err := c.R(context.Background()).
		SetBody(&rawPayloadReader{data: []byte("stream-redirect-payload")}).
		Post(srv.URL + "/start")
	if err != nil || resp == nil || resp.StatusCode() != http.StatusOK {
		t.Fatalf("streaming redirect response=%v err=%v", resp, err)
	}
	select {
	case startBody := <-startBodyCh:
		if startBody != "stream-redirect-payload" {
			t.Fatalf("/start body = %q, want stream-redirect-payload", startBody)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /start body")
	}
	if finalHits.Load() != 1 {
		t.Fatalf("final hits = %d, want 1", finalHits.Load())
	}
}
