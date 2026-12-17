// Package http holds the unified response envelope and business error codes
// (core-architecture §5). The package name "http" shadows net/http by design;
// importers alias the standard library as nethttp.
package http

// Response is the unified envelope for every JSON response. Code 0 means
// success; non-zero carries a business error code (never an HTTP status).
type Response struct {
	Code       int               `json:"code"`
	Message    string            `json:"message"`
	Data       any               `json:"data,omitempty"`
	Pagination *Pagination       `json:"pagination,omitempty"`
	Cursor     *CursorPagination `json:"cursor,omitempty"`
	ReqID      string            `json:"request_id,omitempty"`
}

// Pagination is the offset/page list-endpoint envelope (core §5.1).
type Pagination struct {
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
}

// CursorPagination is the keyset list-endpoint envelope. NextCursor is empty
// when HasMore is false; Total is present only when the query opted into a
// COUNT.
type CursorPagination struct {
	Limit      int    `json:"limit"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
	Total      *int64 `json:"total,omitempty"`
}

// OK builds the success envelope for data.
func OK(data any, reqID string) Response {
	return Response{Code: 0, Message: "success", Data: data, ReqID: reqID}
}
