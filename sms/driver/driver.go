// Package driver is the leaf contract for SMS drivers: Sender/SendRequest/
// SendResult/errors/Driver. It must not import the public sms facade.
package driver

import (
	"context"
	"fmt"

	"github.com/yekern/axon/config"
)

// SendRequest is the driver-agnostic send input. Sign falls back to the
// driver's default sign when empty; template params are supplied either in
// order (Params) or by key (ParamsMap).
type SendRequest struct {
	Phones     []string
	Sign       string
	TemplateID string
	Params     []string
	ParamsMap  map[string]string
}

// SendFailure records one recipient that failed at the vendor.
type SendFailure struct {
	Phone   string
	Code    string
	Message string
}

// SendResult summarizes a send.
type SendResult struct {
	RequestID string
	BizID     string
	Success   int
	Fail      int
	Failures  []SendFailure
}

// PartialError is returned alongside a non-nil SendResult when some recipients
// succeeded and some failed.
type PartialError struct {
	Vendor string
	Result *SendResult
}

func (e *PartialError) Error() string {
	if e == nil {
		return "sms: partial failure"
	}
	vendor := e.Vendor
	prefix := "sms: "
	if vendor != "" {
		prefix += vendor + ": "
	}
	success, fail := 0, 0
	detail := ""
	if e.Result != nil {
		success, fail = e.Result.Success, e.Result.Fail
		if len(e.Result.Failures) > 0 {
			detail = ": " + failureDetail(e.Result.Failures[0])
		}
	}
	return fmt.Sprintf("%spartial failure: %d succeeded, %d failed%s", prefix, success, fail, detail)
}

// AllFailedError is returned alongside the SendResult when every recipient
// failed.
type AllFailedError struct {
	Vendor string
	Result *SendResult
	Reason string
}

func (e *AllFailedError) Error() string {
	if e == nil {
		return "sms: all recipients failed"
	}
	vendor := e.Vendor
	prefix := "sms: "
	if vendor != "" {
		prefix += vendor + ": "
	}
	fail := 0
	reason := e.Reason
	if e.Result != nil {
		fail = e.Result.Fail
		if reason == "" && len(e.Result.Failures) > 0 {
			reason = failureDetail(e.Result.Failures[0])
		}
	}
	if reason != "" {
		return fmt.Sprintf("%sall %d recipients failed: %s", prefix, fail, reason)
	}
	return fmt.Sprintf("%sall %d recipients failed", prefix, fail)
}

func failureDetail(f SendFailure) string {
	detail := f.Code
	if f.Phone != "" {
		if detail != "" {
			detail = f.Phone + ": " + detail
		} else {
			detail = f.Phone
		}
	}
	if f.Message != "" {
		if detail != "" {
			detail += ": " + f.Message
		} else {
			detail = f.Message
		}
	}
	return detail
}

// Sender is the SMS sending contract consumed by business code.
type Sender interface {
	Send(ctx context.Context, req SendRequest) (*SendResult, error)
}

// Driver constructs a Sender from the SMS config.
type Driver interface {
	Name() string
	Open(cfg *config.SmsConfig) (Sender, error)
}
