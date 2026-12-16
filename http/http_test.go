package http

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestResponse(t *testing.T) {
	resp := OK(map[string]string{"a": "1"}, "req-1")
	if resp.Code != 0 || resp.Message != "success" || resp.ReqID != "req-1" {
		t.Fatalf("OK = %+v", resp)
	}
	if resp.Pagination != nil {
		t.Fatal("unexpected pagination")
	}

	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := m["pagination"]; ok {
		t.Fatal("pagination should be omitted when nil")
	}
	if m["data"] == nil {
		t.Fatal("data should be present")
	}
	if m["code"] != float64(0) {
		t.Fatalf("code = %v", m["code"])
	}
}

func TestErrorCode(t *testing.T) {
	cases := []struct {
		code int
		http int
		want int
	}{
		{0, 0, 200},
		{10000, 0, 500},
		{10001, 0, 422},
		{10002, 0, 401},
		{10003, 0, 403},
		{10004, 0, 404},
		{10005, 0, 429},
		{10006, 0, 409},
		{15000, 0, 500}, // unknown framework → 500
		{20001, 0, 200}, // business → transport OK
	}
	for _, c := range cases {
		if got := (&Error{Code: c.code, HTTP: c.http}).HTTPStatus(); got != c.want {
			t.Errorf("code %d → %d, want %d", c.code, got, c.want)
		}
	}

	// explicit HTTP overrides the segment mapping
	if got := (&Error{Code: 20001, HTTP: 400}).HTTPStatus(); got != 400 {
		t.Errorf("explicit HTTP = %d, want 400", got)
	}

	// Error() string + Unwrap
	underlying := errors.New("boom")
	e := &Error{Code: 20001, Message: "custom", Err: underlying}
	if e.Error() != "custom" {
		t.Errorf("Error() = %q", e.Error())
	}
	if !errors.Is(e, underlying) {
		t.Error("Unwrap should expose the underlying error")
	}

	// predefined codes
	if ErrInternal.Code != 10000 || ErrBadRequest.Code != 10001 || ErrUnauthorized.Code != 10002 ||
		ErrForbidden.Code != 10003 || ErrNotFound.Code != 10004 || ErrRateLimit.Code != 10005 || ErrConflict.Code != 10006 {
		t.Fatal("predefined error codes mismatch")
	}

	// nil error → ErrInternal envelope
	env := ErrorEnvelope(nil, "r", nil)
	if env.Code != 10000 || env.Message != "internal server error" {
		t.Fatalf("nil envelope = %+v", env)
	}
	// data flows through
	env2 := ErrorEnvelope(ErrBadRequest, "r2", map[string]string{"f": "x"})
	if env2.Code != 10001 || env2.Data == nil {
		t.Fatalf("data envelope = %+v", env2)
	}
}
