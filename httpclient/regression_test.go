package httpclient_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/httpclient"
)

type gatedReader struct {
	started   chan struct{}
	allow     <-chan struct{}
	once      sync.Once
	remaining int64
}

func (r *gatedReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.allow
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = 's'
	}
	r.remaining -= int64(len(p))
	return len(p), nil
}

type repeatingBody struct {
	remaining int64
	read      atomic.Int64
}

func (r *repeatingBody) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	for i := range p {
		p[i] = 'x'
	}
	r.remaining -= int64(len(p))
	r.read.Add(int64(len(p)))
	return len(p), nil
}

func TestRetryReaderBodyBufferIsBounded(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 2
	c := httpclient.New(cfg, zap.NewNop())
	src := &repeatingBody{remaining: 64 << 20}
	_, err := c.R(context.Background()).
		AddRetryCondition(func(*resty.Response, error) bool { return true }).
		SetBody(src).
		Post(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "too large") || !strings.Contains(err.Error(), "retry") {
		t.Fatalf("oversized reader error = %v, want bounded retry buffer error", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("oversized reader reached server %d times", hits.Load())
	}
	if got := src.read.Load(); got <= 0 || got > 2<<20 {
		t.Fatalf("oversized reader consumed %d bytes, want bounded read (<= %d)", got, 2<<20)
	}
}

func TestRetryDisabledLeavesLargeReaderBodyStreamable(t *testing.T) {
	const size = 2 << 20 // larger than the retry replay buffer limit
	var received atomic.Int64
	serverHit := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(serverHit)
		n, _ := io.Copy(io.Discard, r.Body)
		received.Store(n)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	allow := make(chan struct{})
	var allowOnce sync.Once
	release := func() { allowOnce.Do(func() { close(allow) }) }
	defer release()
	body := &gatedReader{started: make(chan struct{}), allow: allow, remaining: size}

	cfg := fastConfig()
	cfg.Retry = 0
	c := httpclient.New(cfg, zap.NewNop())
	respCh := make(chan error, 1)
	go func() {
		resp, err := c.R(context.Background()).SetBody(body).Post(srv.URL)
		if err == nil && (resp == nil || resp.StatusCode() != http.StatusOK) {
			err = fmt.Errorf("unexpected response %v", resp)
		}
		respCh <- err
	}()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("transport never started reading the request body")
	}
	select {
	case <-serverHit:
		// Headers reached the server while the body reader is still blocked.
	case <-time.After(500 * time.Millisecond):
		release()
		t.Fatal("server did not receive the request before body release; reader was buffered")
	}
	release()
	select {
	case err := <-respCh:
		if err != nil {
			t.Fatalf("streaming reader post: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("streaming post did not finish after body release")
	}
	if got := received.Load(); got != size {
		t.Fatalf("server received %d bytes, want %d", got, size)
	}
}

func TestRetryReplaysMultipartFileReader(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(data))
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 1
	c := httpclient.New(cfg, zap.NewNop())
	resp, err := c.R(context.Background()).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			return err == nil && r != nil && r.StatusCode() >= 500
		}).
		SetFileReader("file", "upload.txt", strings.NewReader("multipart-payload")).
		Post(srv.URL)
	if err != nil || resp == nil || resp.StatusCode() != http.StatusOK {
		t.Fatalf("multipart retry response=%v err=%v", resp, err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("multipart attempts = %d, want 2", attempts.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || !strings.Contains(bodies[0], "multipart-payload") || !strings.Contains(bodies[1], "multipart-payload") {
		t.Fatalf("multipart replay bodies did not contain payload on both attempts: %q", bodies)
	}
}

func TestErrorURLRedactsCredentialQueryParams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), zap.NewNop())
	var out map[string]any
	err := c.Get(context.Background(), srv.URL+"/x?access_key=AKSECRET&secret_key=SKSECRET&api-key=K1", &out)
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
	msg := err.Error()
	for _, secret := range []string{"AKSECRET", "SKSECRET", "K1"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("error leaked %q: %s", secret, msg)
		}
	}
	if !strings.Contains(msg, "***") {
		t.Fatalf("error missing masked marker: %s", msg)
	}
}

func TestSafeURLBlocksUnsafeTargetsByDefault(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	mapped := "http://[::ffff:127.0.0.1]:" + u.Port()
	// Strict programmatic config: SafeURL defaults must already block.
	c := httpclient.New(config.HttpClientConfig{Timeout: 2, ConnectTimeout: 1, Retry: 0}, nil)
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"loopback", srv.URL, "loopback"},
		{"ipv4 mapped ipv6", mapped, "loopback"},
		{"private 10", "http://10.0.0.1/", "private"},
		{"private 172", "http://172.16.0.1/", "private"},
		{"private 192", "http://192.168.1.1/", "private"},
		{"link local", "http://169.254.1.1/", "link-local"},
		{"cloud metadata", "http://169.254.169.254/latest/meta-data/", "cloud metadata"},
		{"alibaba metadata", "http://100.100.100.200/latest/meta-data/", "cloud metadata"},
		{"ipv6 metadata", "http://[fd00:ec2::254]/", "cloud metadata"},
		{"multicast", "http://224.0.0.1/", "multicast"},
		{"unspecified", "http://0.0.0.0/", "unspecified"},
		{"file scheme", "file:///etc/passwd", "scheme"},
		{"ftp scheme", "ftp://example.com/x", "scheme"},
		{"gopher scheme", "gopher://127.0.0.1:70/", "scheme"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := c.Get(context.Background(), tc.url, nil)
			if err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) {
				t.Fatalf("Get(%s) err = %v, want ErrUnsafeURL", tc.url, err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("Get(%s) err = %q, want %q", tc.url, err, tc.want)
			}
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("blocked requests reached loopback server: %d", hits.Load())
	}
	// Escape hatch uses the same policy.
	if _, err := c.R(context.Background()).Get(srv.URL); err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) {
		t.Fatalf("escape hatch error = %v, want ErrUnsafeURL", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("blocked escape hatch reached loopback server: %d", hits.Load())
	}
}

func TestSafeURLAllowPrivateAndHostAllowlist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.AllowPrivateIPs = true
	cfg.AllowedHosts = []string{"127.0.0.1"}
	c := httpclient.New(cfg, nil)
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Get(context.Background(), srv.URL, &out); err != nil || !out.OK {
		t.Fatalf("allowlisted loopback Get: %+v, %v", out, err)
	}

	cfg2 := fastConfig()
	cfg2.AllowPrivateIPs = true
	cfg2.AllowedHosts = []string{"api.example.com", "*.internal.example.com"}
	c2 := httpclient.New(cfg2, nil)
	if err := c2.Get(context.Background(), srv.URL, nil); err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) || !strings.Contains(err.Error(), "allowed_hosts") {
		t.Fatalf("non-allowlisted host err = %v, want allowed_hosts error", err)
	}

	// Cloud metadata remains blocked even for trusted-private mode.
	cfgMeta := fastConfig()
	cfgMeta.AllowPrivateIPs = true
	metaClient := httpclient.New(cfgMeta, nil)
	if err := metaClient.Get(context.Background(), "http://169.254.169.254/", nil); err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) || !strings.Contains(err.Error(), "cloud metadata") {
		t.Fatalf("metadata with allow_private_ips err = %v, want cloud metadata block", err)
	}
}

func TestSafeURLRedirectPolicy(t *testing.T) {
	ctx := context.Background()

	t.Run("https to http downgrade blocked", func(t *testing.T) {
		var httpHits atomic.Int32
		plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpHits.Add(1)
			_, _ = w.Write([]byte("plain"))
		}))
		defer plain.Close()
		secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plain.URL, http.StatusFound)
		}))
		defer secure.Close()
		cfg := fastConfig()
		cfg.SkipVerify = true
		cfg.Retry = 0
		c := httpclient.New(cfg, nil)
		err := c.Get(ctx, secure.URL, nil)
		if err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) || !strings.Contains(err.Error(), "https to http") {
			t.Fatalf("downgrade err = %v, want https->http block", err)
		}
		if httpHits.Load() != 0 {
			t.Fatalf("downgrade reached http server %d times", httpHits.Load())
		}
	})

	t.Run("cross-origin strips sensitive headers and same-origin keeps", func(t *testing.T) {
		type seenHeaders struct {
			auth, apiKey, cookie string
		}
		target := make(chan seenHeaders, 2)
		origin := make(chan seenHeaders, 2)
		targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			target <- seenHeaders{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("Cookie")}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}))
		defer targetSrv.Close()
		originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/redirect":
				origin <- seenHeaders{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("Cookie")}
				http.Redirect(w, r, targetSrv.URL+"/target", http.StatusFound)
			case "/same":
				http.Redirect(w, r, "/target", http.StatusFound)
			case "/target":
				target <- seenHeaders{r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), r.Header.Get("Cookie")}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		defer originSrv.Close()
		c := httpclient.New(fastConfig(), nil)
		resp, err := c.R(ctx).
			SetHeader("Authorization", "Bearer secret").
			SetHeader("X-Api-Key", "api-secret").
			SetHeader("Cookie", "sid=secret").
			Get(originSrv.URL + "/redirect")
		if err != nil || resp.StatusCode() != http.StatusOK {
			t.Fatalf("cross-origin redirect: resp=%v err=%v", resp, err)
		}
		first := <-origin
		if first.auth != "Bearer secret" || first.apiKey != "api-secret" || first.cookie != "sid=secret" {
			t.Fatalf("origin headers missing before redirect: %+v", first)
		}
		got := <-target
		if got.auth != "" || got.apiKey != "" || got.cookie != "" {
			t.Fatalf("cross-origin redirect leaked sensitive headers: %+v", got)
		}

		resp, err = c.R(ctx).
			SetHeader("Authorization", "Bearer same").
			SetHeader("X-Api-Key", "same-key").
			Get(originSrv.URL + "/same")
		if err != nil || resp.StatusCode() != http.StatusOK {
			t.Fatalf("same-origin redirect: resp=%v err=%v", resp, err)
		}
		got = <-target
		if got.auth != "Bearer same" || got.apiKey != "same-key" {
			t.Fatalf("same-origin redirect dropped headers: %+v", got)
		}
	})

	t.Run("redirect target policy and count", func(t *testing.T) {
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		}))
		defer origin.Close()
		c := httpclient.New(fastConfig(), nil)
		err := c.Get(ctx, origin.URL, nil)
		if err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("blocked redirect target err = %v", err)
		}

		var chainHits atomic.Int32
		var chain *httptest.Server
		chain = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := chainHits.Add(1)
			http.Redirect(w, r, fmt.Sprintf("%s/r%d", chain.URL, n), http.StatusFound)
		}))
		defer chain.Close()
		cfg := fastConfig()
		cfg.MaxRedirects = 2
		c2 := httpclient.New(cfg, nil)
		err = c2.Get(ctx, chain.URL, nil)
		if err == nil || !errors.Is(err, httpclient.ErrUnsafeURL) || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("redirect limit err = %v, want redirect limit error", err)
		}
		if got := chainHits.Load(); got != 3 {
			t.Fatalf("redirect chain hits = %d, want initial + 2 redirects = 3", got)
		}
	})
}

func TestHTTPClientSafeURLConfig(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.toml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(empty)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.HttpClient.AllowPrivateIPs || cfg.HttpClient.MaxRedirects != 10 {
		t.Fatalf("safe URL defaults = allow_private=%v max_redirects=%d", cfg.HttpClient.AllowPrivateIPs, cfg.HttpClient.MaxRedirects)
	}
	if len(cfg.HttpClient.AllowedSchemes) != 2 || cfg.HttpClient.AllowedSchemes[0] != "http" || cfg.HttpClient.AllowedSchemes[1] != "https" {
		t.Fatalf("default allowed_schemes = %v", cfg.HttpClient.AllowedSchemes)
	}
	customPath := filepath.Join(dir, "custom.toml")
	if err := os.WriteFile(customPath, []byte(`[http_client]
allowed_schemes = ["https"]
allowed_hosts = ["api.example.com", "*.internal.example.com"]
allow_private_ips = true
max_redirects = 3
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(customPath)
	if err != nil {
		t.Fatalf("Load custom: %v", err)
	}
	if len(cfg.HttpClient.AllowedSchemes) != 1 || cfg.HttpClient.AllowedSchemes[0] != "https" ||
		len(cfg.HttpClient.AllowedHosts) != 2 || !cfg.HttpClient.AllowPrivateIPs || cfg.HttpClient.MaxRedirects != 3 {
		t.Fatalf("custom safe URL config = %+v", cfg.HttpClient)
	}
	t.Setenv("AXON_HTTP_CLIENT_MAX_REDIRECTS", "4")
	cfg, err = config.Load(empty)
	if err != nil || cfg.HttpClient.MaxRedirects != 4 {
		t.Fatalf("env max_redirects = %+v, %v; want 4", cfg.HttpClient, err)
	}
	t.Setenv("AXON_HTTP_CLIENT_MAX_REDIRECTS", "")
	for name, content := range map[string]string{
		"bad scheme":  "[http_client]\nallowed_schemes = [\"ftp\"]\n",
		"bad host":    "[http_client]\nallowed_hosts = [\"http://evil.example\"]\n",
		"empty host":  "[http_client]\nallowed_hosts = [\"\"]\n",
		"bad redir":   "[http_client]\nmax_redirects = -1\n",
		"wildcard":    "[http_client]\nallowed_hosts = [\"*example.com\"]\n",
		"host w/port": "[http_client]\nallowed_hosts = [\"example.com:443\"]\n",
	} {
		path := filepath.Join(dir, "bad.toml")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(path); err == nil {
			t.Fatalf("%s should be rejected", name)
		}
	}
}
