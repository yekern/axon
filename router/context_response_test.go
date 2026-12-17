package router

import (
	"encoding/json"
	nethttp "net/http"
	"testing"

	"github.com/yekern/axon/http"
)

func TestContextResponse(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/success", func(c *Context) { c.Success(map[string]string{"k": "v"}) })
	r.GET("/fail", func(c *Context) { c.Fail(http.ErrNotFound) })
	r.GET("/faildata", func(c *Context) { c.FailWithData(http.ErrBadRequest, map[string]string{"email": "bad"}) })

	// success
	w := doRequest(t, r, "GET", "/success")
	if w.Code != nethttp.StatusOK {
		t.Fatalf("success status = %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["code"] != float64(0) {
		t.Fatalf("success code = %v", body["code"])
	}
	if body["data"].(map[string]any)["k"] != "v" {
		t.Fatalf("success data = %v", body["data"])
	}

	// fail → 404, business code 10004
	w = doRequest(t, r, "GET", "/fail")
	if w.Code != nethttp.StatusNotFound {
		t.Fatalf("fail status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["code"] != float64(10004) {
		t.Fatalf("fail code = %v", body["code"])
	}
	if body["message"] != "not found" {
		t.Fatalf("fail message = %v", body["message"])
	}

	// faildata → 422, business code 10001, data present
	w = doRequest(t, r, "GET", "/faildata")
	if w.Code != 422 {
		t.Fatalf("faildata status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body["code"] != float64(10001) {
		t.Fatalf("faildata code = %v", body["code"])
	}
	if body["data"].(map[string]any)["email"] != "bad" {
		t.Fatalf("faildata data = %v", body["data"])
	}
}

func TestPaginate(t *testing.T) {
	r := newTestRouter(t)
	var got *http.Pagination
	r.GET("/list", func(c *Context) {
		got = c.Paginate(2, 50, 123)
		c.Success([]int{1, 2, 3}, got)
	})

	w := doRequest(t, r, "GET", "/list")
	if got.Total != 123 || got.Page != 2 || got.PageSize != 50 {
		t.Fatalf("paginate = %+v", got)
	}

	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	pg := body["pagination"].(map[string]any)
	if pg["total"] != float64(123) || pg["page"] != float64(2) || pg["page_size"] != float64(50) {
		t.Fatalf("pagination envelope = %v", pg)
	}

	// defaults: page≥1, page_size default 20
	p := (&Context{}).Paginate(0, 0, 0)
	if p.Page != 1 || p.PageSize != 20 {
		t.Fatalf("defaults = %+v", p)
	}
	// cap at 100
	p = (&Context{}).Paginate(1, 500, 0)
	if p.PageSize != 100 {
		t.Fatalf("cap = %+v", p)
	}
}

func TestCursorPaginate(t *testing.T) {
	r := newTestRouter(t)
	r.GET("/feed", func(c *Context) {
		c.SuccessCursor([]string{"a", "b"}, c.CursorPaginate(200, "abc", true, 42))
	})
	w := doRequest(t, r, "GET", "/feed")
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	cur, ok := body["cursor"].(map[string]any)
	if !ok {
		t.Fatalf("cursor envelope missing: %v", body)
	}
	if cur["limit"] != float64(100) || cur["next_cursor"] != "abc" || cur["has_more"] != true || cur["total"] != float64(42) {
		t.Fatalf("cursor envelope = %v", cur)
	}
	if _, exists := body["pagination"]; exists {
		t.Fatalf("unexpected page pagination: %v", body)
	}

	// defaults / no more pages clears next cursor / optional total
	p := (&Context{}).CursorPaginate(0, "ignored", false)
	if p.Limit != 20 || p.NextCursor != "" || p.HasMore || p.Total != nil {
		t.Fatalf("cursor defaults = %+v", p)
	}
	p = (&Context{}).CursorPaginate(50, "next", true, 7)
	if p.Total == nil || *p.Total != 7 {
		t.Fatalf("cursor total = %+v", p)
	}
}
