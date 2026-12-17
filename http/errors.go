package http

import "github.com/yekern/axon/support/apierror"

// Error is re-exported from support/apierror so database/router adapters can
// refer to the neutral error type without importing gin or this HTTP package.
type Error = apierror.Error

// Predefined framework errors (aliases to the neutral definitions).
var (
	ErrInternal        = apierror.ErrInternal
	ErrBadRequest      = apierror.ErrBadRequest
	ErrUnauthorized    = apierror.ErrUnauthorized
	ErrForbidden       = apierror.ErrForbidden
	ErrNotFound        = apierror.ErrNotFound
	ErrRateLimit       = apierror.ErrRateLimit
	ErrConflict        = apierror.ErrConflict
	ErrPayloadTooLarge = apierror.ErrPayloadTooLarge
)

// ErrorEnvelope builds the failure envelope for err. Message i18n (MsgID ->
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
