package testutil

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// Response wraps an httptest.ResponseRecorder and provides assertions that
// understand the framework's unified response envelope (code/message/data).
type Response struct {
	t  *testing.T
	rr *httptest.ResponseRecorder
}

// AssertStatus asserts the HTTP status code and returns r for chaining.
func (r *Response) AssertStatus(code int) *Response {
	r.t.Helper()
	if r.rr.Code != code {
		r.t.Fatalf("testutil: expected HTTP status %d, got %d (body: %s)", code, r.rr.Code, r.rr.Body.String())
	}
	return r
}

// AssertCode asserts the business code in the unified JSON envelope
// ({"code": ...}) and returns r for chaining. The envelope must contain a
// "code" field, including for success code 0.
func (r *Response) AssertCode(code int) *Response {
	r.t.Helper()
	var env struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(r.rr.Body.Bytes(), &env); err != nil {
		r.t.Fatalf("testutil: expected JSON envelope with code %d, body %q: %v", code, r.rr.Body.String(), err)
	}
	if env.Code == nil {
		r.t.Fatalf("testutil: response envelope has no code field (body: %s)", r.rr.Body.String())
	}
	if *env.Code != code {
		r.t.Fatalf("testutil: expected business code %d, got %d (body: %s)", code, *env.Code, r.rr.Body.String())
	}
	return r
}

// JSON unmarshals the response body into v.
func (r *Response) JSON(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.rr.Body.Bytes(), v); err != nil {
		r.t.Fatalf("testutil: unmarshal response body %q: %v", r.rr.Body.String(), err)
	}
}
