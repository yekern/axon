// Package sms provides a unified SMS Sender interface with pluggable drivers.
// log is built in for local development; aliyun/tencent/huawei drivers are
// added in T21; custom vendors are injected via bootstrap.Options.SmsDrivers —
// sms.md.
package sms

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/yekern/axon/config"
)

// errNoPhones is returned by senders when a request has no recipients.
var errNoPhones = errors.New("sms: no recipient phones")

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

// SendResult summarizes a send: vendor receipt ids, per-phone success/failure
// counts, and per-recipient failure details when the vendor reports them.
type SendResult struct {
	RequestID string
	BizID     string
	Success   int
	Fail      int
	Failures  []SendFailure
}

// PartialError is returned alongside a non-nil SendResult when some recipients
// succeeded and some failed. Inspect Result (and Result.Failures) for details.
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
// failed (or the vendor rejected the whole request).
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

func failuresFor(phones []string, code, message string) []SendFailure {
	if len(phones) == 0 {
		return nil
	}
	out := make([]SendFailure, 0, len(phones))
	for _, p := range phones {
		out = append(out, SendFailure{Phone: p, Code: code, Message: message})
	}
	return out
}

// finalizeSendResult applies the unified SMS contract: complete success returns
// (res, nil); partial success returns (res, *PartialError); zero success with
// failures returns (res, *AllFailedError).
func finalizeSendResult(vendor string, res *SendResult) (*SendResult, error) {
	if res == nil {
		return nil, errors.New("sms: empty send result")
	}
	if res.Fail == 0 {
		return res, nil
	}
	if res.Success > 0 {
		return res, &PartialError{Vendor: vendor, Result: res}
	}
	return res, &AllFailedError{Vendor: vendor, Result: res}
}

// Sender is the SMS sending contract consumed by business code.
type Sender interface {
	Send(ctx context.Context, req SendRequest) (*SendResult, error)
}

// Driver constructs a Sender from the SMS config. Name returns the value
// matched against [sms] driver; built-ins come from defaultDrivers and custom
// vendors are injected via bootstrap.Options.SmsDrivers — interface injection,
// no global registry.
type Driver interface {
	Name() string
	Open(cfg *config.SmsConfig) (Sender, error)
}

func defaultDrivers() []Driver {
	return []Driver{aliyunDriver{}, tencentDriver{}, huaweiDriver{}, logDriver{}}
}

func mergeDrivers(builtin, custom []Driver) []Driver {
	if len(custom) == 0 {
		return builtin
	}
	byName := make(map[string]Driver, len(builtin)+len(custom))
	for _, d := range builtin {
		byName[canonicalDriverName(d.Name())] = d
	}
	for _, d := range custom {
		byName[canonicalDriverName(d.Name())] = d
	}
	out := make([]Driver, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	return out
}

// New builds the sender for the configured driver. Extra drivers extend or
// override the built-ins (T21 adds aliyun/tencent/huawei).
func New(cfg *config.SmsConfig, drivers ...Driver) (Sender, error) {
	if cfg == nil {
		return nil, errors.New("sms: config is required")
	}
	name := normalizeDriver(cfg.Driver)
	for _, d := range mergeDrivers(defaultDrivers(), drivers) {
		if canonicalDriverName(d.Name()) == name {
			return d.Open(cfg)
		}
	}
	return nil, fmt.Errorf("sms: unsupported driver %q", cfg.Driver)
}

// CheckProduction rejects the log driver in production so a misconfigured
// deployment never silently drops SMS messages.
func CheckProduction(cfg *config.SmsConfig, env string) error {
	if cfg == nil || env != "production" {
		return nil
	}
	if normalizeDriver(cfg.Driver) == "log" {
		return errors.New("sms: driver \"log\" is not allowed in production")
	}
	return nil
}

func normalizeDriver(s string) string {
	s = canonicalDriverName(s)
	if s == "" {
		return "log"
	}
	return s
}

// canonicalDriverName lowercases and trims a driver name for matching, so
// custom drivers work regardless of Name() casing.
func canonicalDriverName(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// firstNonEmpty returns the first non-empty string, resolving signature
// precedence (request sign → [sms] default_sign → vendor section).
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// validateParams rejects ambiguous requests that supply both ordered Params
// and named ParamsMap; drivers otherwise disagree on which one wins.
func validateParams(req SendRequest) error {
	if len(req.Params) > 0 && len(req.ParamsMap) > 0 {
		return errors.New("sms: supply either Params or ParamsMap, not both")
	}
	return nil
}

// paramValues normalizes a request's template variables into positional order:
// Params verbatim when supplied, otherwise ParamsMap values in sorted key
// order (positional vendors such as Tencent/Huawei ignore keys).
func paramValues(req SendRequest) []string {
	if len(req.Params) > 0 {
		return req.Params
	}
	if len(req.ParamsMap) == 0 {
		return nil
	}
	keys := make([]string, 0, len(req.ParamsMap))
	for k := range req.ParamsMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, req.ParamsMap[k])
	}
	return out
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
