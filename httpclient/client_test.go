package httpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/httpclient"
	"github.com/yekern/axon/logger"
)

func fastConfig() config.HttpClientConfig {
	return config.HttpClientConfig{
		Timeout:         2,
		ConnectTimeout:  1,
		Retry:           0,
		RetryWait:       "1ms",
		RetryMaxWait:    "5ms",
		AllowPrivateIPs: true, // httptest servers listen on loopback
	}
}

func TestGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/get":
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":1,"name":"axon"}`))
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"missing item"}`))
		case "/badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`not-json`))
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil)
	var out struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := c.Get(context.Background(), srv.URL+"/get", &out); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if out.ID != 1 || out.Name != "axon" {
		t.Fatalf("Get result = %+v", out)
	}
	if err := c.Get(context.Background(), srv.URL+"/get", nil); err != nil {
		t.Fatalf("Get nil result: %v", err)
	}

	// Non-2xx returns *httpclient.Error with status + body summary.
	err := c.Get(context.Background(), srv.URL+"/notfound", &out)
	if err == nil {
		t.Fatal("expected error for 404")
	}
	var apiErr *httpclient.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type = %T (%v), want *httpclient.Error", err, err)
	}
	if apiErr.StatusCode != http.StatusNotFound || !strings.Contains(apiErr.Body, "missing item") {
		t.Fatalf("httpclient.Error = %+v", apiErr)
	}
	if !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "missing item") {
		t.Fatalf("error string = %q", err.Error())
	}

	// Invalid JSON for a result returns a decode error.
	if err := c.Get(context.Background(), srv.URL+"/badjson", &out); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("bad json error = %v", err)
	}

	// Empty 2xx body leaves result untouched.
	out.ID = 7
	if err := c.Get(context.Background(), srv.URL+"/empty", &out); err != nil {
		t.Fatalf("empty body Get: %v", err)
	}
	if out.ID != 7 {
		t.Fatalf("result mutated on empty body: %+v", out)
	}

	// Nil client returns an error instead of panicking (including escape hatch,
	// which must not send an unconfigured request).
	var nilClient *httpclient.Client
	if err := nilClient.Get(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("nil client should error")
	}
	var nilHits atomic.Int32
	nilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nilHits.Add(1)
	}))
	defer nilSrv.Close()
	if _, err := nilClient.R(context.Background()).Get(nilSrv.URL); err == nil || !strings.Contains(err.Error(), "nil client") {
		t.Fatalf("nil client escape hatch err = %v", err)
	}
	if nilHits.Load() != 0 {
		t.Fatalf("nil client escape hatch sent %d request(s)", nilHits.Load())
	}

	// Transport errors must not leak raw URL query secrets through url.Error.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL + "/x?token=transport-secret&page=1"
	dead.Close()
	err = c.Get(context.Background(), deadURL, nil)
	if err == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(err.Error(), "transport-secret") {
		t.Fatalf("transport error leaked query secret: %v", err)
	}
	if !strings.Contains(err.Error(), "token=***") {
		t.Fatalf("transport error missing masked URL: %v", err)
	}
}

func TestPost(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte("content-type=" + ct))
			return
		}
		var got payload
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"method": r.Method,
				"name":   got.Name,
				"n":      got.N,
			})
		case http.MethodDelete:
			_ = json.NewEncoder(w).Encode(map[string]any{"method": r.Method})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil)
	var out struct {
		Method string `json:"method"`
		Name   string `json:"name"`
		N      int    `json:"n"`
	}
	if err := c.Post(context.Background(), srv.URL+"/p", payload{Name: "axon", N: 3}, &out); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if out.Method != http.MethodPost || out.Name != "axon" || out.N != 3 {
		t.Fatalf("Post result = %+v", out)
	}

	out = struct {
		Method string `json:"method"`
		Name   string `json:"name"`
		N      int    `json:"n"`
	}{}
	if err := c.Put(context.Background(), srv.URL+"/p", payload{Name: "put", N: 4}, &out); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if out.Method != http.MethodPut || out.Name != "put" || out.N != 4 {
		t.Fatalf("Put result = %+v", out)
	}

	// Delete sends no body; server's content-type check is bypassed for DELETE
	// without body only when handler doesn't require it, so use a dedicated
	// endpoint.
	delSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"method":"DELETE"}`))
	}))
	defer delSrv.Close()
	out = struct {
		Method string `json:"method"`
		Name   string `json:"name"`
		N      int    `json:"n"`
	}{}
	if err := c.Delete(context.Background(), delSrv.URL+"/d", &out); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if out.Method != http.MethodDelete {
		t.Fatalf("Delete result = %+v", out)
	}
}

func TestRetry(t *testing.T) {
	var flaky atomic.Int32
	var always atomic.Int32
	var postFlaky atomic.Int32
	var postEscape atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/flaky":
			if flaky.Add(1) <= 2 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/always":
			always.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		case "/post":
			if postFlaky.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "/post-escape":
			if postEscape.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 2
	cfg.RetryWait = "1ms"
	cfg.RetryMaxWait = "5ms"
	c := httpclient.New(cfg, nil)

	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Get(context.Background(), srv.URL+"/flaky", &out); err != nil {
		t.Fatalf("flaky Get: %v", err)
	}
	if !out.OK || flaky.Load() != 3 {
		t.Fatalf("flaky ok=%v calls=%d, want 3", out.OK, flaky.Load())
	}

	// Exhausted retries: Retry=1 means 2 total attempts.
	cfg2 := cfg
	cfg2.Retry = 1
	c1 := httpclient.New(cfg2, nil)
	if err := c1.Get(context.Background(), srv.URL+"/always", nil); err == nil {
		t.Fatal("expected error after retries exhausted")
	}
	if always.Load() != 2 {
		t.Fatalf("always calls = %d, want 2", always.Load())
	}

	// POST is not retried by default.
	if err := c.Post(context.Background(), srv.URL+"/post", map[string]any{"a": 1}, nil); err == nil {
		t.Fatal("expected POST error")
	}
	if postFlaky.Load() != 1 {
		t.Fatalf("POST default retries = %d calls, want 1", postFlaky.Load())
	}

	// Escape-hatch io.Reader bodies within the bounded replay limit are
	// buffered on the first attempt so retries replay the same payload.
	var readerBodies atomic.Int32
	readerCh := make(chan string, 2)
	readerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		readerCh <- string(b)
		if readerBodies.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer readerSrv.Close()
	cfgReader := fastConfig()
	cfgReader.Retry = 1
	cReader := httpclient.New(cfgReader, nil)
	resp, err := cReader.R(context.Background()).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			if err != nil {
				return true
			}
			return r != nil && r.StatusCode() >= http.StatusInternalServerError
		}).
		SetBody(strings.NewReader("reader-payload")).
		Post(readerSrv.URL)
	if err != nil || resp.StatusCode() != http.StatusOK {
		t.Fatalf("reader replay post: status=%v err=%v", resp, err)
	}
	if readerBodies.Load() != 2 {
		t.Fatalf("reader replay attempts = %d, want 2", readerBodies.Load())
	}
	for i := 0; i < 2; i++ {
		if got := <-readerCh; got != "reader-payload" {
			t.Fatalf("reader attempt %d body = %q", i+1, got)
		}
	}

	// Escape hatch can explicitly opt POST into retries.
	resp, err = c.R(context.Background()).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			if err != nil {
				return true
			}
			return r != nil && r.StatusCode() >= http.StatusInternalServerError
		}).
		SetHeader("Content-Type", "application/json").
		SetBody([]byte(`{"a":1}`)).
		Post(srv.URL + "/post-escape")
	if err != nil {
		t.Fatalf("POST escape retry: %v", err)
	}
	if resp.StatusCode() != http.StatusOK || postEscape.Load() != 2 {
		t.Fatalf("POST escape status=%d calls=%d", resp.StatusCode(), postEscape.Load())
	}
}

func TestOverallTimeoutAcrossRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Timeout = 1
	cfg.Retry = 5
	cfg.RetryWait = "10ms"
	cfg.RetryMaxWait = "10ms"
	c := httpclient.New(cfg, nil)

	start := time.Now()
	if err := c.Get(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("overall timeout exceeded across retries: %v (calls=%d)", elapsed, calls.Load())
	}
}

func TestTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Timeout = 1
	cfg.Retry = 2
	c := httpclient.New(cfg, nil)
	start := time.Now()
	err := c.Get(context.Background(), srv.URL+"/slow", nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("Get took %v, want ~1s timeout", elapsed)
	}
	if calls.Load() != 1 {
		t.Fatalf("timeout retried: calls=%d, want 1", calls.Load())
	}

	// Context cancellation also stops retries and returns promptly.
	var cancelCalls atomic.Int32
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelCalls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer cancelSrv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	err = c.Get(ctx, cancelSrv.URL+"/slow", nil)
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("cancelled Get took %v", elapsed)
	}
	if cancelCalls.Load() != 1 {
		t.Fatalf("cancelled request retried: calls=%d, want 1", cancelCalls.Load())
	}
}

func TestRequestID(t *testing.T) {
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("X-Request-ID"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil)
	ctx := logger.WithRequestID(context.Background(), "req-123")
	if err := c.Get(ctx, srv.URL, nil); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v, _ := got.Load().(string); v != "req-123" {
		t.Fatalf("X-Request-ID = %q, want req-123", v)
	}
	if err := c.Get(context.Background(), srv.URL, nil); err != nil {
		t.Fatalf("Get without id: %v", err)
	}
	if v, _ := got.Load().(string); v != "" {
		t.Fatalf("X-Request-ID without ctx = %q, want empty", v)
	}
}

type escapedRequest struct {
	method, custom, reqID, query, body string
}

func TestEscapeHatch(t *testing.T) {
	captured := make(chan escapedRequest, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		captured <- escapedRequest{
			method: r.Method,
			custom: r.Header.Get("X-Custom"),
			reqID:  r.Header.Get("X-Request-ID"),
			query:  r.URL.Query().Get("q"),
			body:   string(b),
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), nil)
	ctx := logger.WithRequestID(context.Background(), "escape-1")
	req := c.R(ctx).SetHeader("X-Custom", "v1").SetQueryParam("q", "7")
	if req.Context() != ctx {
		t.Fatal("R(ctx) did not bind the request context")
	}
	resp, err := req.Get(srv.URL + "/e")
	if err != nil {
		t.Fatalf("escape Get: %v", err)
	}
	if resp.StatusCode() != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode())
	}
	seen := <-captured
	if seen.method != http.MethodGet || seen.custom != "v1" || seen.reqID != "escape-1" || seen.query != "7" {
		t.Fatalf("escape request seen = %+v", seen)
	}

	// Raw body + custom content type through the escape hatch.
	resp, err = c.R(ctx).
		SetHeader("Content-Type", "text/plain").
		SetBody("raw-body").
		Post(srv.URL + "/e")
	if err != nil || resp.StatusCode() != http.StatusOK {
		t.Fatalf("escape raw post: resp=%v err=%v", resp, err)
	}
	seen = <-captured
	if seen.method != http.MethodPost || seen.body != "raw-body" || seen.reqID != "escape-1" {
		t.Fatalf("escape raw post seen = %+v", seen)
	}

	// Explicit X-Request-ID header overrides the ctx-derived value.
	_, err = c.R(ctx).SetHeader("X-Request-ID", "override-id").Get(srv.URL + "/e")
	if err != nil {
		t.Fatalf("override request: %v", err)
	}
	if seen = <-captured; seen.reqID != "override-id" {
		t.Fatalf("override X-Request-ID = %q", seen.reqID)
	}
}

func TestSkipVerify(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tls":true}`))
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.SkipVerify = false
	strict := httpclient.New(cfg, nil)
	if err := strict.Get(context.Background(), srv.URL, nil); err == nil {
		t.Fatal("self-signed TLS server should fail with SkipVerify=false")
	}

	cfg.SkipVerify = true
	insecure := httpclient.New(cfg, nil)
	var out struct {
		TLS bool `json:"tls"`
	}
	if err := insecure.Get(context.Background(), srv.URL, &out); err != nil {
		t.Fatalf("SkipVerify=true Get: %v", err)
	}
	if !out.TLS {
		t.Fatalf("TLS result = %+v", out)
	}
}

func TestResponseBodyLimit(t *testing.T) {
	var okCalls, notFoundCalls, errCalls, smallCalls atomic.Int32
	big := strings.Repeat("a", 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			okCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(big))
		case "/notfound":
			notFoundCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(big))
		case "/error":
			errCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(big))
		case "/small":
			smallCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/exact":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("b", 128)))
		}
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 2
	cfg.RetryWait = "1ms"
	cfg.RetryMaxWait = "2ms"
	cfg.MaxResponseBytes = 128
	c := httpclient.New(cfg, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		path  string
		calls *atomic.Int32
	}{
		{"/ok", &okCalls},
		{"/notfound", &notFoundCalls},
		{"/error", &errCalls},
	} {
		err := c.Get(ctx, srv.URL+tc.path, nil)
		if err == nil {
			t.Fatalf("GET %s succeeded despite exceeding max_response_bytes", tc.path)
		}
		if !errors.Is(err, resty.ErrResponseBodyTooLarge) {
			t.Fatalf("GET %s error = %v, want ErrResponseBodyTooLarge", tc.path, err)
		}
		if !strings.Contains(err.Error(), "max_response_bytes=128") || !strings.Contains(err.Error(), "too large") {
			t.Fatalf("GET %s error = %q, want explicit limit info", tc.path, err)
		}
		if got := tc.calls.Load(); got != 1 {
			t.Fatalf("GET %s calls = %d, want 1 (oversized response must not retry)", tc.path, got)
		}
	}

	// Body at the limit is accepted; smaller response decodes normally.
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Get(ctx, srv.URL+"/exact", nil); err != nil {
		t.Fatalf("exact-limit response rejected: %v", err)
	}
	if err := c.Get(ctx, srv.URL+"/small", &out); err != nil || !out.OK {
		t.Fatalf("small response = %+v, %v", out, err)
	}
	if smallCalls.Load() != 1 {
		t.Fatalf("small GET calls = %d, want 1", smallCalls.Load())
	}

	// Custom larger limit accepts the previously rejected body.
	cfg2 := fastConfig()
	cfg2.MaxResponseBytes = 4096
	c2 := httpclient.New(cfg2, nil)
	if err := c2.Get(ctx, srv.URL+"/ok", nil); err != nil {
		t.Fatalf("custom limit rejected 2KB body: %v", err)
	}
}

func TestHTTPClientMaxResponseBytesConfig(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.toml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(empty)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.HttpClient.MaxResponseBytes != 10<<20 {
		t.Fatalf("default max_response_bytes = %d, want %d", cfg.HttpClient.MaxResponseBytes, 10<<20)
	}

	custom := filepath.Join(dir, "custom.toml")
	if err := os.WriteFile(custom, []byte("[http_client]\nmax_response_bytes = 2048\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(custom)
	if err != nil {
		t.Fatalf("Load custom: %v", err)
	}
	if cfg.HttpClient.MaxResponseBytes != 2048 {
		t.Fatalf("custom max_response_bytes = %d, want 2048", cfg.HttpClient.MaxResponseBytes)
	}

	t.Setenv("AXON_HTTP_CLIENT_MAX_RESPONSE_BYTES", "4096")
	cfg, err = config.Load(empty)
	if err != nil {
		t.Fatalf("Load env override: %v", err)
	}
	if cfg.HttpClient.MaxResponseBytes != 4096 {
		t.Fatalf("env max_response_bytes = %d, want 4096", cfg.HttpClient.MaxResponseBytes)
	}

	t.Setenv("AXON_HTTP_CLIENT_MAX_RESPONSE_BYTES", "0")
	if _, err := config.Load(empty); err == nil || !strings.Contains(err.Error(), "max_response_bytes") {
		t.Fatalf("zero max_response_bytes error = %v, want config validation error", err)
	}
	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("[http_client]\nmax_response_bytes = -1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_HTTP_CLIENT_MAX_RESPONSE_BYTES", "")
	if _, err := config.Load(bad); err == nil || !strings.Contains(err.Error(), "max_response_bytes") {
		t.Fatalf("negative max_response_bytes error = %v, want config validation error", err)
	}
}

func TestLogMasking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"secret":"body-secret"}`))
	}))
	defer srv.Close()

	core, logs := observer.New(zapcore.DebugLevel)
	c := httpclient.New(fastConfig(), zap.New(core))
	var out map[string]any
	if err := c.Get(context.Background(), srv.URL+"/x?token=query-secret&page=1", &out); err != nil {
		t.Fatalf("Get: %v", err)
	}
	entries := logs.FilterMessage("httpclient response").All()
	if len(entries) == 0 {
		t.Fatal("expected httpclient response debug log")
	}
	foundURL := false
	for _, entry := range entries {
		for _, f := range entry.Context {
			val := fmt.Sprint(f.String)
			if strings.Contains(val, "query-secret") || strings.Contains(val, "body-secret") {
				t.Fatalf("log field leaked secret: %s=%s", f.Key, val)
			}
			if f.Key == "url" {
				foundURL = true
				if !strings.Contains(val, "token=***") || !strings.Contains(val, "page=1") {
					t.Fatalf("masked url = %q", val)
				}
			}
		}
	}
	if !foundURL {
		t.Fatal("response log missing url field")
	}

	// Escape hatch forcing resty debug must still not leak headers/bodies.
	_, err := c.R(context.Background()).
		SetDebug(true).
		SetHeader("Authorization", "Bearer top-secret").
		SetHeader("X-API-Key", "api-secret-key").
		SetBody([]byte(`{"password":"body-pass"}`)).
		Post(srv.URL + "/debug?token=debug-token")
	if err != nil {
		t.Fatalf("debug escape post: %v", err)
	}
	for _, entry := range logs.All() {
		vals := []string{entry.Message}
		for _, f := range entry.Context {
			vals = append(vals, fmt.Sprint(f.String))
		}
		for _, v := range vals {
			for _, secret := range []string{"top-secret", "api-secret-key", "body-pass", "body-secret", "debug-token"} {
				if strings.Contains(v, secret) {
					t.Fatalf("log leaked %q: %s", secret, v)
				}
			}
		}
	}
}
