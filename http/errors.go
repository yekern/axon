package http

import "fmt"

// Error is a business error with a code, an HTTP status, and (from T17) an
// i18n message key. Code segments: 0 success; 1xxxx framework/general;
// 2xxxx+ business-custom. Err holds an underlying error that is logged but
// never exposed to the client.
type Error struct {
	Code    int    // business error code
	HTTP    int    // HTTP status; 0 → derived from the code segment
	MsgID   string // i18n message key (defaults to Message when empty)
	Message string // fallback text
	Err     error  // underlying error (log only)
	Data    any    // extra data (field errors etc.)
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("error code %d", e.Code)
}

// Unwrap exposes the underlying error for errors.Is/As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// HTTPStatus returns the HTTP status: e.HTTP if set, otherwise derived from
// the code segment — 0→200; 1xxxx→framework mapping (default 500); 2xxxx+→200
// (transport OK, the business code in the body carries the outcome).
func (e *Error) HTTPStatus() int {
	if e == nil {
		return 500
	}
	if e.HTTP != 0 {
		return e.HTTP
	}
	switch e.Code {
	case 0:
		return 200
	case 10000:
		return 500
	case 10001:
		return 422
	case 10002:
		return 401
	case 10003:
		return 403
	case 10004:
		return 404
	case 10005:
		return 429
	case 10006:
		return 409
	case 10007:
		return 413
	default:
		if e.Code >= 20000 {
			return 200
		}
		return 500
	}
}

// Predefined framework errors.
var (
	ErrInternal        = &Error{Code: 10000, HTTP: 500, Message: "internal server error"}
	ErrBadRequest      = &Error{Code: 10001, HTTP: 422, Message: "bad request"}
	ErrUnauthorized    = &Error{Code: 10002, HTTP: 401, Message: "unauthorized"}
	ErrForbidden       = &Error{Code: 10003, HTTP: 403, Message: "forbidden"}
	ErrNotFound        = &Error{Code: 10004, HTTP: 404, Message: "not found"}
	ErrRateLimit       = &Error{Code: 10005, HTTP: 429, Message: "too many requests"}
	ErrConflict        = &Error{Code: 10006, HTTP: 409, Message: "conflict"}
	ErrPayloadTooLarge = &Error{Code: 10007, HTTP: 413, Message: "request body too large"}
)

// ErrorEnvelope builds the failure envelope for err. Message i18n (MsgID →
// localized text) lands in T17; until then Message is used verbatim.
func ErrorEnvelope(err *Error, reqID string, data any) Response {
	if err == nil {
		err = ErrInternal
	}
	if data == nil {
		data = err.Data
	}
	return Response{
		Code:    err.Code,
		Message: err.Message,
		Data:    data,
		ReqID:   reqID,
	}
}
