// Package httpclient is a thin wrapper over go-resty/resty providing default
// timeouts, retry with backoff (idempotent methods only), JSON helpers,
// request-id propagation, safe debug logging, connection pooling and TLS
// verification control - httpclient.md.
package httpclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-resty/resty/v2"
	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	axonlogger "github.com/yekern/axon/logger"
)

const (
	defaultTimeout          = 10 // seconds
	defaultConnectTimeout   = 3  // seconds
	defaultRetryWait        = 200 * time.Millisecond
	defaultRetryMaxWait     = 2 * time.Second
	defaultMaxIdleConns     = 100
	defaultMaxIdlePerHost   = 10
	defaultMaxResponseBytes = 10 << 20
	maxErrorBodyRunes       = 512
	// maxRetryBodyBytes caps the replay buffer for io.Reader request bodies
	// when retries are enabled. Larger bodies fail before any network I/O
	// instead of being read unboundedly into memory.
	maxRetryBodyBytes = 1 << 20
	// internalRequestBodyHeader carries a one-shot transport handoff token for
	// streaming reader bodies or deferred oversized-body errors. The
	// RoundTripper removes it before the request leaves the process.
	internalRequestBodyHeader = "X-Axon-Internal-Request-State"
)

// Error is returned for non-2xx HTTP responses. It carries the status code and
// a truncated body summary for callers/tests; the URL has sensitive query
// values masked.
type Error struct {
	Method     string
	URL        string
	StatusCode int
	Status     string
	Body       string
}

func (e *Error) Error() string {
	return fmt.Sprintf("httpclient: %s %s: %s: %s", e.Method, e.URL, e.Status, e.Body)
}

// Client wraps a configured resty client.
type Client struct {
	r                *resty.Client
	log              *zap.Logger
	timeout          time.Duration
	retry            int
	maxResponseBytes int64
	requestStates    *sync.Map
	requestStateSeq  atomic.Uint64
}

// New builds a client from cfg. Safety defaults apply for zero timeout /
// connect_timeout / pool sizes / wait strings; retry honors zero (config
// defaults supply 2). A nil logger is replaced by a no-op logger.
func New(cfg config.HttpClientConfig, log *zap.Logger) *Client {
	if log == nil {
		log = zap.NewNop()
	}
	timeoutSec := cfg.Timeout
	if timeoutSec <= 0 {
		timeoutSec = defaultTimeout
	}
	connectSec := cfg.ConnectTimeout
	if connectSec <= 0 {
		connectSec = defaultConnectTimeout
	}
	maxIdle := cfg.MaxIdleConns
	if maxIdle <= 0 {
		maxIdle = defaultMaxIdleConns
	}
	maxIdlePerHost := cfg.MaxIdlePerHost
	if maxIdlePerHost <= 0 {
		maxIdlePerHost = defaultMaxIdlePerHost
	}
	retry := cfg.Retry
	if retry < 0 {
		retry = 0
	}
	maxResponseBytes := cfg.MaxResponseBytes
	if maxResponseBytes <= 0 {
		maxResponseBytes = defaultMaxResponseBytes
	}
	if maxInt := int64(^uint(0) >> 1); maxResponseBytes > maxInt {
		maxResponseBytes = maxInt
	}
	wait := parseWait(cfg.RetryWait, defaultRetryWait, "retry_wait", log)
	maxWait := parseWait(cfg.RetryMaxWait, defaultRetryMaxWait, "retry_max_wait", log)
	if maxWait < wait {
		maxWait = wait
	}
	if cfg.SkipVerify {
		log.Warn("httpclient: TLS certificate verification disabled (skip_verify=true)")
	}

	connectDur := time.Duration(connectSec) * time.Second
	overallDur := time.Duration(timeoutSec) * time.Second
	tlsTimeout := connectDur
	if overallDur < tlsTimeout {
		tlsTimeout = overallDur
	}
	policy := newSafePolicy(cfg, connectDur)
	transport := &http.Transport{
		// SafeURL validates the actual destination IP at dial time; an
		// environment proxy would hide the target address from that check.
		Proxy:                 nil,
		DialContext:           policy.dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   maxIdlePerHost,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   tlsTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: cfg.SkipVerify, //nolint:gosec // explicit opt-in config (httpclient.md)
			MinVersion:         tls.VersionTLS12,
		},
	}
	requestStates := &sync.Map{}
	hc := &http.Client{
		Transport: &requestStateRoundTripper{
			base:   &safeRoundTripper{base: transport, policy: policy},
			states: requestStates,
		},
		CheckRedirect: policy.checkRedirect,
	}
	r := resty.NewWithClient(hc)
	r.SetTimeout(time.Duration(timeoutSec) * time.Second)
	r.SetRetryCount(retry)
	r.SetRetryWaitTime(wait)
	r.SetRetryMaxWaitTime(maxWait)
	// Multipart file/field readers are reset by resty between retries. Our
	// oversized-body errors are returned by the RoundTripper (which gives
	// resty a non-nil response) so retry conditions cannot hit resty's nil
	// response dereference on that path.
	r.SetRetryResetReaders(true)
	r.SetResponseBodyLimit(int(maxResponseBytes))
	r.SetLogger(restyLogger{log: log})
	c := &Client{
		r:                r,
		log:              log,
		timeout:          time.Duration(timeoutSec) * time.Second,
		retry:            retry,
		maxResponseBytes: maxResponseBytes,
		requestStates:    requestStates,
	}
	r.AddRetryCondition(c.shouldRetry)
	r.OnBeforeRequest(func(_ *resty.Client, req *resty.Request) error {
		// Force-disable resty's debug dumps (they include headers/bodies).
		req.Debug = false
		if req.Header != nil && req.Header.Get(internalRequestBodyHeader) != "" {
			// A body state was already prepared on the first attempt (for
			// example an oversized retry body). Keep a safe placeholder so
			// resty never tries to read the rejected/streaming reader.
			req.Body = []byte{}
			return nil
		}
		if c.retry <= 0 {
			if rd, ok := req.Body.(io.Reader); ok && supportsStreamingBody(req.Method) && shouldRelayRawReader(rd) {
				if req.Header == nil {
					req.Header = make(http.Header)
				}
				if req.Header.Get("Content-Type") == "" {
					req.Header.Set("Content-Type", readerContentType(rd))
				}
				c.setRequestBodyState(req, &requestBodyState{body: asReadCloser(rd)})
				req.Body = []byte{}
			}
			return nil
		}
		if req.Attempt > 1 {
			return nil
		}
		rd, ok := req.Body.(io.Reader)
		if !ok {
			return nil
		}
		data, err := readRetryBody(rd)
		if err != nil {
			// Defer the error to the RoundTripper: resty then returns a
			// non-nil Response, keeping RetryResetReaders safe when a user
			// retry condition fires on this pre-send error.
			c.setRequestBodyState(req, &requestBodyState{err: err})
			req.Body = []byte{}
			return nil
		}
		req.Body = data
		return nil
	})
	r.OnAfterResponse(func(_ *resty.Client, resp *resty.Response) error {
		if resp != nil {
			c.cleanupRequestBodyState(resp.Request)
		}
		return nil
	})
	r.OnAfterResponse(c.logResponse)
	r.OnError(func(req *resty.Request, _ error) {
		c.cleanupRequestBodyState(req)
	})
	return c
}

// requestBodyState carries either a streaming reader body or a deferred
// pre-send error from the resty hook to the transport layer.
type requestBodyState struct {
	body io.ReadCloser
	err  error
}

// requestStateRoundTripper applies internal request body handoffs before the
// safe round tripper and removes the internal marker header from outgoing
// HTTP requests.
type requestStateRoundTripper struct {
	base   http.RoundTripper
	states *sync.Map
}

func (t *requestStateRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return t.base.RoundTrip(req)
	}
	token := req.Header.Get(internalRequestBodyHeader)
	if token == "" {
		return t.base.RoundTrip(req)
	}
	req.Header.Del(internalRequestBodyHeader)
	raw, ok := t.states.Load(token)
	if !ok {
		return nil, errors.New("httpclient: internal request body state missing")
	}
	st, ok := raw.(*requestBodyState)
	if !ok || st == nil {
		return nil, errors.New("httpclient: invalid internal request body state")
	}
	if st.err != nil {
		return nil, st.err
	}
	if _, loaded := t.states.LoadAndDelete(token); !loaded {
		return nil, errors.New("httpclient: internal request body state already consumed")
	}
	req.Body = st.body
	req.ContentLength = -1
	req.GetBody = nil
	req.Header.Del("Content-Length")
	resp, err := t.base.RoundTrip(req)
	if err != nil && req.Body != nil {
		_ = req.Body.Close()
	}
	return resp, err
}

func (t *requestStateRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (c *Client) setRequestBodyState(req *resty.Request, st *requestBodyState) {
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	token := fmt.Sprintf("axon-%d", c.requestStateSeq.Add(1))
	c.requestStates.Store(token, st)
	req.Header.Set(internalRequestBodyHeader, token)
}

func (c *Client) cleanupRequestBodyState(req *resty.Request) {
	if c == nil || c.requestStates == nil || req == nil || req.Header == nil {
		return
	}
	token := req.Header.Get(internalRequestBodyHeader)
	if token == "" {
		return
	}
	if raw, ok := c.requestStates.LoadAndDelete(token); ok {
		if st, _ := raw.(*requestBodyState); st != nil && st.body != nil {
			_ = st.body.Close()
		}
	}
	req.Header.Del(internalRequestBodyHeader)
}

func supportsStreamingBody(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func shouldRelayRawReader(rd io.Reader) bool {
	if rd == http.NoBody {
		return false
	}
	switch rd.(type) {
	case *bytes.Buffer, *bytes.Reader, *strings.Reader:
		return false
	default:
		return true
	}
}

func asReadCloser(rd io.Reader) io.ReadCloser {
	if rc, ok := rd.(io.ReadCloser); ok {
		return rc
	}
	return io.NopCloser(rd)
}

// readerContentType mirrors resty's DetectContentType for the reader types
// that are relayed to the transport (standard buffer/string readers are left
// to resty/net/http).
func readerContentType(rd io.Reader) string {
	v := reflect.ValueOf(rd)
	if !v.IsValid() {
		return "text/plain; charset=utf-8"
	}
	v = reflect.Indirect(v)
	if !v.IsValid() {
		return "text/plain; charset=utf-8"
	}
	switch v.Kind() {
	case reflect.Struct, reflect.Map, reflect.Slice:
		return "application/json"
	default:
		return "text/plain; charset=utf-8"
	}
}

func readRetryBody(rd io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(rd, maxRetryBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("httpclient: buffer request body: %w", err)
	}
	if len(data) > maxRetryBodyBytes {
		return nil, fmt.Errorf("httpclient: request body too large to buffer for retry (limit %d bytes); use retry=0 for streaming uploads", maxRetryBodyBytes)
	}
	return data, nil
}

func parseWait(raw string, def time.Duration, field string, log *zap.Logger) time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return def
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		log.Warn("httpclient: invalid duration, using default",
			zap.String("field", field), zap.String("value", s), zap.Duration("default", def))
		return def
	}
	return d
}

// R returns a preconfigured resty request bound to ctx (context propagation,
// request-id header from ctx; client timeout/retry/log apply). Complex
// requests can chain resty methods off it; AddRetryCondition(func(...) bool {
// return true }) explicitly enables retry for POST/PATCH.
func (c *Client) R(ctx context.Context) *resty.Request {
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.r == nil {
		// A nil client's escape hatch must fail without making an unconfigured
		// network request (and still propagate ctx request-id).
		dead := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("httpclient: nil client")
		})}
		req := resty.NewWithClient(dead).R().SetContext(ctx)
		if rid := axonlogger.FromRequestID(ctx); rid != "" {
			req.SetHeader("X-Request-ID", rid)
		}
		return req
	}
	req := c.r.R().SetContext(ctx)
	if rid := axonlogger.FromRequestID(ctx); rid != "" {
		req.SetHeader("X-Request-ID", rid)
	}
	return req
}

// Get performs a GET request and unmarshals a JSON response into result.
func (c *Client) Get(ctx context.Context, rawURL string, result any) error {
	return c.do(ctx, http.MethodGet, rawURL, nil, result)
}

// Post performs a JSON POST request and unmarshals a JSON response into result.
func (c *Client) Post(ctx context.Context, rawURL string, body any, result any) error {
	return c.do(ctx, http.MethodPost, rawURL, body, result)
}

// Put performs a JSON PUT request and unmarshals a JSON response into result.
func (c *Client) Put(ctx context.Context, rawURL string, body any, result any) error {
	return c.do(ctx, http.MethodPut, rawURL, body, result)
}

// Delete performs a DELETE request and unmarshals a JSON response into result.
func (c *Client) Delete(ctx context.Context, rawURL string, result any) error {
	return c.do(ctx, http.MethodDelete, rawURL, nil, result)
}

func (c *Client) do(ctx context.Context, method, rawURL string, body, result any) error {
	if c == nil || c.r == nil {
		return errors.New("httpclient: nil client")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c.timeout > 0 {
		// Overall timeout across all retry attempts (http.Client.Timeout below
		// is per attempt). Keep a caller's stricter deadline.
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > c.timeout {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.timeout)
			defer cancel()
		}
	}
	req := c.R(ctx)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("httpclient: marshal request body: %w", err)
		}
		req.SetHeader("Content-Type", "application/json")
		req.SetBody(data)
	}
	resp, err := req.Execute(method, rawURL)
	safe := safeURL(rawURL)
	if err != nil {
		if errors.Is(err, resty.ErrResponseBodyTooLarge) {
			return fmt.Errorf("httpclient: %s %s: response body too large: exceeds max_response_bytes=%d: %w",
				method, safe, c.maxResponseBytes, resty.ErrResponseBodyTooLarge)
		}
		return fmt.Errorf("httpclient: %s %s: %w", method, safe, sanitizeError(err))
	}
	if resp == nil {
		return fmt.Errorf("httpclient: %s %s: empty response", method, safe)
	}
	if status := resp.StatusCode(); status < 200 || status >= 300 {
		return &Error{
			Method:     method,
			URL:        safe,
			StatusCode: status,
			Status:     resp.Status(),
			Body:       bodySnippet(resp.Body()),
		}
	}
	if result == nil {
		return nil
	}
	raw := resp.Body()
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return fmt.Errorf("httpclient: decode %s %s response: %w", method, safe, err)
	}
	return nil
}

// shouldRetry retries idempotent methods on transport errors (except
// cancellation/timeout) and retryable statuses (408/429/5xx). POST/PATCH are
// opt-in via Request.AddRetryCondition on the R(ctx) escape hatch.
func (c *Client) shouldRetry(resp *resty.Response, err error) bool {
	if resp == nil || resp.Request == nil {
		return false
	}
	switch resp.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
	default:
		return false
	}
	if err != nil {
		if errors.Is(err, resty.ErrResponseBodyTooLarge) || errors.Is(err, ErrUnsafeURL) {
			return false
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return false
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return false
		}
		return true
	}
	status := resp.StatusCode()
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

func (c *Client) logResponse(_ *resty.Client, resp *resty.Response) error {
	if c == nil || c.log == nil || resp == nil || resp.Request == nil {
		return nil
	}
	req := resp.Request
	l := c.log
	if rid := axonlogger.FromRequestID(req.Context()); rid != "" {
		l = l.With(zap.String("request_id", rid))
	}
	status := 0
	if resp.RawResponse != nil {
		status = resp.StatusCode()
	}
	latency := resp.Time()
	if latency <= 0 && !req.Time.IsZero() {
		latency = time.Since(req.Time)
	}
	l.Debug("httpclient response",
		zap.String("method", req.Method),
		zap.String("url", safeURL(req.URL)),
		zap.Int("status", status),
		zap.Duration("latency", latency),
		zap.Int("attempt", req.Attempt),
	)
	return nil
}

// roundTripFunc adapts a function to http.RoundTripper (nil-client guard).
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// sanitizeError replaces the raw URL embedded in net/http *url.Error values
// with its masked form while preserving the wrapped cause (errors.Is/As).
func sanitizeError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue != nil {
		sanitized := *ue
		sanitized.URL = safeURL(ue.URL)
		return &sanitized
	}
	return err
}

func safeURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return axonlogger.Mask(raw)
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = axonlogger.Mask(u.RawQuery)
	}
	return u.String()
}

func bodySnippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > maxErrorBodyRunes {
		return string(r[:maxErrorBodyRunes]) + "..."
	}
	return s
}

// restyLogger routes resty's internal retry/error messages to the injected
// zap logger at debug (masked), avoiding resty's default stdout logging.
type restyLogger struct {
	log *zap.Logger
}

func (l restyLogger) logf(format string, v ...any) {
	if l.log == nil {
		return
	}
	l.log.Debug("httpclient resty", zap.String("message", axonlogger.Mask(fmt.Sprintf(format, v...))))
}

func (l restyLogger) Errorf(format string, v ...any) { l.logf(format, v...) }
func (l restyLogger) Warnf(format string, v ...any)  { l.logf(format, v...) }
func (l restyLogger) Debugf(format string, v ...any) { l.logf(format, v...) }

// HTTPClient exposes the underlying *http.Client (e.g. for tracing.OnHTTPClient
// or transport customization on the escape hatch).
func (c *Client) HTTPClient() *http.Client {
	if c == nil || c.r == nil {
		return nil
	}
	return c.r.GetClient()
}

// CloseIdleConnections releases idle keep-alive connections (shutdown hook).
func (c *Client) CloseIdleConnections() {
	if hc := c.HTTPClient(); hc != nil {
		hc.CloseIdleConnections()
	}
}
