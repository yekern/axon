// Package smsutil holds shared SMS validation/result helpers used by core and
// optional cloud drivers. It must not import public sms.
package smsutil

import (
	"errors"
	"sort"

	"github.com/yekern/axon/sms/driver"
)

// ErrNoPhones is returned by senders when a request has no recipients.
var ErrNoPhones = errors.New("sms: no recipient phones")

// FirstNonEmpty returns the first non-empty string.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ValidateParams rejects ambiguous requests that supply both Params and
// ParamsMap.
func ValidateParams(req driver.SendRequest) error {
	if len(req.Params) > 0 && len(req.ParamsMap) > 0 {
		return errors.New("sms: supply either Params or ParamsMap, not both")
	}
	return nil
}

// ParamValues normalizes template variables into positional order.
func ParamValues(req driver.SendRequest) []string {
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

// StrVal dereferences a *string or returns "".
func StrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// FailuresFor builds per-phone failure records.
func FailuresFor(phones []string, code, message string) []driver.SendFailure {
	if len(phones) == 0 {
		return nil
	}
	out := make([]driver.SendFailure, 0, len(phones))
	for _, p := range phones {
		out = append(out, driver.SendFailure{Phone: p, Code: code, Message: message})
	}
	return out
}

// FinalizeSendResult applies the unified SMS contract.
func FinalizeSendResult(vendor string, res *driver.SendResult) (*driver.SendResult, error) {
	if res == nil {
		return nil, errors.New("sms: empty send result")
	}
	if res.Fail == 0 {
		return res, nil
	}
	if res.Success > 0 {
		return res, &driver.PartialError{Vendor: vendor, Result: res}
	}
	return res, &driver.AllFailedError{Vendor: vendor, Result: res}
}
