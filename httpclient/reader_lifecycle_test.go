package httpclient_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/yekern/axon/httpclient"
)

type countingReadCloser struct {
	data    []byte
	off     int
	err     error
	closes  atomic.Int32
	readErr bool
}

func (r *countingReadCloser) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		if r.readErr {
			r.readErr = false
			return 0, r.err
		}
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	if r.err != nil {
		// Return the error after delivering the configured data once.
		r.readErr = true
	}
	return n, nil
}

func (r *countingReadCloser) Close() error {
	r.closes.Add(1)
	return nil
}

type repeatingReadCloser struct {
	remaining int64
	closes    atomic.Int32
}

func (r *repeatingReadCloser) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	for i := range int(n) {
		p[i] = 'x'
	}
	r.remaining -= n
	return int(n), nil
}

func (r *repeatingReadCloser) Close() error {
	r.closes.Add(1)
	return nil
}

type blockingReadCloser struct {
	started     chan struct{}
	unblock     chan struct{}
	startOnce   sync.Once
	unblockOnce sync.Once
	closes      atomic.Int32
}

func newBlockingReadCloser() *blockingReadCloser {
	return &blockingReadCloser{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
}

func (r *blockingReadCloser) Read(p []byte) (int, error) {
	r.startOnce.Do(func() { close(r.started) })
	<-r.unblock
	return 0, io.ErrClosedPipe
}

func (r *blockingReadCloser) Close() error {
	r.closes.Add(1)
	r.unblockOnce.Do(func() { close(r.unblock) })
	return nil
}

func TestRetryReaderClosesReadCloser(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 1
	cfg.RetryWait = "1ms"
	cfg.RetryMaxWait = "2ms"
	c := httpclient.New(cfg, nil)

	t.Run("success closes once", func(t *testing.T) {
		hits.Store(0)
		rc := &countingReadCloser{data: []byte("close-me")}
		resp, err := c.R(context.Background()).SetBody(rc).Post(srv.URL)
		if err != nil || resp == nil || resp.StatusCode() != http.StatusOK {
			t.Fatalf("Post: resp=%v err=%v", resp, err)
		}
		if got := rc.closes.Load(); got != 1 {
			t.Fatalf("Close calls = %d, want 1", got)
		}
		if hits.Load() != 1 {
			t.Fatalf("server hits = %d, want 1", hits.Load())
		}
	})

	t.Run("read error closes once and does not send", func(t *testing.T) {
		hits.Store(0)
		rc := &countingReadCloser{data: []byte("partial"), err: errors.New("read boom")}
		_, err := c.R(context.Background()).SetBody(rc).Post(srv.URL)
		if err == nil || !strings.Contains(err.Error(), "read boom") {
			t.Fatalf("read error = %v, want read boom", err)
		}
		if got := rc.closes.Load(); got != 1 {
			t.Fatalf("Close calls = %d, want 1", got)
		}
		if hits.Load() != 0 {
			t.Fatalf("server hits = %d, want 0", hits.Load())
		}
	})

	t.Run("oversize closes once despite retries", func(t *testing.T) {
		hits.Store(0)
		cfg := fastConfig()
		cfg.Retry = 2
		cfg.RetryWait = "1ms"
		cfg.RetryMaxWait = "2ms"
		c2 := httpclient.New(cfg, nil)
		rc := &repeatingReadCloser{remaining: 2 << 20}
		_, err := c2.R(context.Background()).
			AddRetryCondition(func(*resty.Response, error) bool { return true }).
			SetBody(rc).
			Post(srv.URL)
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Fatalf("oversize error = %v, want too large", err)
		}
		if got := rc.closes.Load(); got != 1 {
			t.Fatalf("Close calls = %d, want 1", got)
		}
		if hits.Load() != 0 {
			t.Fatalf("server hits = %d, want 0", hits.Load())
		}
	})
}

func TestRetryReaderHonorsContextDeadline(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := fastConfig()
	cfg.Retry = 1
	cfg.RetryWait = "1ms"
	cfg.RetryMaxWait = "2ms"
	c := httpclient.New(cfg, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rc := newBlockingReadCloser()
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := c.R(ctx).SetBody(rc).Post(srv.URL)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("blocked reader waited %v after deadline", elapsed)
		}
	case <-time.After(2 * time.Second):
		_ = rc.Close()
		t.Fatal("request stayed blocked after context deadline")
	}
	if got := rc.closes.Load(); got != 1 {
		t.Fatalf("Close calls = %d, want 1", got)
	}
	if hits.Load() != 0 {
		t.Fatalf("server hits = %d, want 0", hits.Load())
	}
}
