package testutil

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yekern/axon/support"
)

// Request is a fluent HTTP request builder bound to an App.
type Request struct {
	app      *App
	t        *testing.T
	method   string
	path     string
	header   http.Header
	body     any
	hasJSON  bool
	identity *support.Identity
}

// WithAuth injects id as the authenticated identity for this request without
// issuing a JWT. The default harness auth factory reads it; AuthRequired
// routes pass and AuthOptional routes see the identity. Passing nil clears it.
func (r *Request) WithAuth(id *support.Identity) *Request {
	r.identity = id
	return r
}

// WithHeader sets a request header (last value wins per key).
func (r *Request) WithHeader(key, value string) *Request {
	if r.header == nil {
		r.header = make(http.Header)
	}
	r.header.Set(key, value)
	return r
}

// WithJSON encodes body as JSON and sets Content-Type application/json (unless
// a Content-Type header was already provided).
func (r *Request) WithJSON(body any) *Request {
	r.body = body
	r.hasJSON = true
	return r
}

// Do executes the request against the harness router and returns its Response.
func (r *Request) Do() *Response {
	r.t.Helper()
	ctx := context.Background()
	if r.identity != nil {
		ctx = context.WithValue(ctx, identityCtxKey{}, r.identity)
	}
	var bodyReader *bytes.Reader
	if r.hasJSON {
		data, err := json.Marshal(r.body)
		if err != nil {
			r.t.Fatalf("testutil: marshal JSON request body: %v", err)
		}
		bodyReader = bytes.NewReader(data)
		if r.header.Get("Content-Type") == "" {
			r.header.Set("Content-Type", "application/json")
		}
	}
	var req *http.Request
	if bodyReader != nil {
		req = httptest.NewRequest(r.method, r.path, bodyReader)
	} else {
		req = httptest.NewRequest(r.method, r.path, nil)
	}
	req = req.WithContext(ctx)
	for k, values := range r.header {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	rr := httptest.NewRecorder()
	r.app.Router.Handler().ServeHTTP(rr, req)
	return &Response{t: r.t, rr: rr}
}
