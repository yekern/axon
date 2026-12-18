package httpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/go-resty/resty/v2"
)

// maxRetryBodyBytes caps the replay buffer for io.Reader request bodies when
// retries are enabled. Larger bodies fail before any network I/O instead of
// being read unboundedly into memory.
const maxRetryBodyBytes = 1 << 20

type requestStateKind uint8

const (
	requestStateStream requestStateKind = iota + 1
	requestStateRetry
	requestStateError
)

// multipartReplay snapshots the first generated multipart request so retries do
// not depend on resty seek-resetting unexported file/field readers.
type multipartReplay struct {
	getBody       func() (io.ReadCloser, error)
	contentLength int64
	contentType   string
	method        string
}

type requestBodyState struct {
	mu            sync.Mutex
	kind          requestStateKind
	stream        io.ReadCloser
	err           error
	finished      bool
	replayChecked bool
	replay        *multipartReplay
}

type requestStateContextKey struct{}

// requestStateRoundTripper applies request-scoped body state before the safe
// round tripper. State travels through the request context (never a user
// controllable header), so cloned transports and redirects see the same state.
type requestStateRoundTripper struct {
	base http.RoundTripper
}

func (t *requestStateRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return t.base.RoundTrip(req)
	}
	st := requestBodyStateFromContext(req.Context())
	if st == nil {
		return t.base.RoundTrip(req)
	}

	st.mu.Lock()
	if st.finished {
		st.mu.Unlock()
		return t.base.RoundTrip(req)
	}
	switch st.kind {
	case requestStateError:
		err := st.err
		st.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return t.base.RoundTrip(req)
	case requestStateStream:
		body := st.stream
		if body == nil {
			// The streaming body was already handed to the transport (for
			// example a redirect hop after the first request).
			st.mu.Unlock()
			return t.base.RoundTrip(req)
		}
		st.stream = nil
		st.mu.Unlock()
		req.Body = body
		req.ContentLength = -1
		if req.Header != nil {
			req.Header.Del("Content-Length")
		}
		req.GetBody = nil
		resp, err := t.base.RoundTrip(req)
		if err != nil {
			_ = body.Close()
		}
		return resp, err
	case requestStateRetry:
		checked := st.replayChecked
		replay := st.replay
		st.mu.Unlock()
		if checked {
			if replay != nil && req.Method == replay.method && isMultipartForm(req.Header.Get("Content-Type")) {
				return t.roundTripReplay(req, replay)
			}
			return t.base.RoundTrip(req)
		}
		if !isMultipartForm(req.Header.Get("Content-Type")) {
			st.mu.Lock()
			st.replayChecked = true
			st.mu.Unlock()
			return t.base.RoundTrip(req)
		}
		replay, err := captureMultipartReplay(req)
		if err != nil {
			return nil, err
		}
		st.mu.Lock()
		st.replayChecked = true
		st.replay = replay
		st.mu.Unlock()
		return t.base.RoundTrip(req)
	default:
		st.mu.Unlock()
		return t.base.RoundTrip(req)
	}
}

func (t *requestStateRoundTripper) roundTripReplay(req *http.Request, replay *multipartReplay) (*http.Response, error) {
	if replay == nil || replay.getBody == nil {
		return t.base.RoundTrip(req)
	}
	body, err := replay.getBody()
	if err != nil {
		return nil, fmt.Errorf("httpclient: replay multipart request body: %w", err)
	}
	req.Body = body
	req.GetBody = replay.getBody
	req.ContentLength = replay.contentLength
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Content-Type", replay.contentType)
	req.Header.Del("Content-Length")
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		_ = body.Close()
	}
	return resp, err
}

func captureMultipartReplay(req *http.Request) (*multipartReplay, error) {
	replay := &multipartReplay{
		getBody:       req.GetBody,
		contentLength: req.ContentLength,
		contentType:   req.Header.Get("Content-Type"),
		method:        req.Method,
	}
	if replay.getBody != nil {
		return replay, nil
	}
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	data, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("httpclient: buffer multipart request body: %w", err)
	}
	makeBody := func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.GetBody = makeBody
	req.ContentLength = int64(len(data))
	replay.getBody = makeBody
	replay.contentLength = int64(len(data))
	return replay, nil
}

func (t *requestStateRoundTripper) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func isMultipartForm(contentType string) bool {
	if contentType == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil {
		return strings.EqualFold(mediaType, "multipart/form-data")
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data")
}

func requestBodyStateFromContext(ctx context.Context) *requestBodyState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(requestStateContextKey{}).(*requestBodyState)
	return st
}

func withRequestBodyState(ctx context.Context, st *requestBodyState) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestStateContextKey{}, st)
}

func (s *requestBodyState) isFinished() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finished
}

func (s *requestBodyState) cleanup() {
	if s == nil {
		return
	}
	s.mu.Lock()
	body := s.stream
	s.stream = nil
	s.err = nil
	s.replay = nil
	s.finished = true
	s.mu.Unlock()
	if body != nil {
		_ = body.Close()
	}
}

func (c *Client) prepareRequest(req *resty.Request) error {
	if req == nil {
		return nil
	}
	// Force-disable resty's debug dumps (they include headers/bodies).
	req.Debug = false
	if existing := requestBodyStateFromContext(req.Context()); existing != nil && !existing.isFinished() {
		// State was prepared on the first attempt; retry attempts must not
		// re-read the original reader or overwrite the retry snapshot.
		return nil
	}
	if c.retry <= 0 {
		rd, ok := req.Body.(io.Reader)
		if !ok || !supportsStreamingBody(req.Method) || !shouldRelayRawReader(rd) {
			return nil
		}
		if req.Header == nil {
			req.Header = make(http.Header)
		}
		if req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", readerContentType(rd))
		}
		st := &requestBodyState{kind: requestStateStream, stream: asReadCloser(rd)}
		req.SetContext(withRequestBodyState(req.Context(), st))
		// Keep an unknown-length reader placeholder so resty/net/http record
		// the request as having a non-replayable body (GetBody nil). The
		// transport replaces it with the actual streaming reader.
		req.Body = requestBodyPlaceholder{}
		return nil
	}
	st := &requestBodyState{kind: requestStateRetry}
	if rd, ok := req.Body.(io.Reader); ok {
		data, err := readRetryBody(req.Context(), rd)
		if err != nil {
			st.kind = requestStateError
			st.err = err
			req.Body = []byte{}
		} else {
			req.Body = data
		}
	}
	req.SetContext(withRequestBodyState(req.Context(), st))
	return nil
}

func (c *Client) cleanupRequestState(req *resty.Request) {
	if req == nil {
		return
	}
	if st := requestBodyStateFromContext(req.Context()); st != nil {
		st.cleanup()
	}
}

type requestBodyPlaceholder struct{}

func (requestBodyPlaceholder) Read([]byte) (int, error) { return 0, io.EOF }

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

func readRetryBody(ctx context.Context, rd io.Reader) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	closeBody := func() {}
	closer, hasCloser := rd.(io.Closer)
	if hasCloser {
		var once sync.Once
		closeBody = func() {
			once.Do(func() { _ = closer.Close() })
		}
	}
	// Always close the caller's body exactly once on every exit path.
	defer closeBody()

	done := make(chan struct{})
	defer close(done)
	if hasCloser && ctx.Done() != nil {
		// Closing a blocking reader is the only portable way to interrupt a
		// Read that does not observe context itself.
		go func() {
			select {
			case <-ctx.Done():
				closeBody()
			case <-done:
			}
		}()
	}

	data := make([]byte, 0, 32*1024)
	buf := make([]byte, 32*1024)
	reader := io.LimitReader(rd, maxRetryBodyBytes+1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("httpclient: buffer request body: %w", err)
		}
		n, rerr := reader.Read(buf)
		if n > 0 {
			if len(data)+n > maxRetryBodyBytes {
				return nil, fmt.Errorf("httpclient: request body too large to buffer for retry (limit %d bytes); use retry=0 for streaming uploads", maxRetryBodyBytes)
			}
			data = append(data, buf[:n]...)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return data, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("httpclient: buffer request body: %w", ctxErr)
			}
			return nil, fmt.Errorf("httpclient: buffer request body: %w", rerr)
		}
	}
}
