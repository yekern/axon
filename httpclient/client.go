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
	"net"
	"net/http"
	"net/url"
	"strings"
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
	hc := &http.Client{
		Transport: &requestStateRoundTripper{
			base: &safeRoundTripper{base: transport, policy: policy},
		},
		CheckRedirect: policy.checkRedirect,
	}
	r := resty.NewWithClient(hc)
	r.SetTimeout(time.Duration(timeoutSec) * time.Second)
	r.SetRetryCount(retry)
	r.SetRetryWaitTime(wait)
	r.SetRetryMaxWaitTime(maxWait)
	// Resty v2.17 dereferences resp in Backoff's reader reset when a pre-send
	// error (resp == nil) reaches a user retry condition. Keep its reset
	// disabled; multipart replay is handled by request state in the transport.
	r.SetRetryResetReaders(false)
	r.SetResponseBodyLimit(int(maxResponseBytes))
	r.SetLogger(restyLogger{log: log})
	c := &Client{
		r:                r,
		log:              log,
		timeout:          time.Duration(timeoutSec) * time.Second,
		retry:            retry,
		maxResponseBytes: maxResponseBytes,
	}
	r.AddRetryCondition(c.shouldRetry)
	r.OnBeforeRequest(func(_ *resty.Client, req *resty.Request) error {
		return c.prepareRequest(req)
	})
	r.OnAfterResponse(c.logResponse)
	r.OnSuccess(func(_ *resty.Client, resp *resty.Response) {
		if resp != nil {
			c.cleanupRequestState(resp.Request)
		}
	})
	r.OnError(func(req *resty.Request, _ error) {
		c.cleanupRequestState(req)
	})
	r.OnPanic(func(req *resty.Request, _ error) {
		c.cleanupRequestState(req)
	})
	return c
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
