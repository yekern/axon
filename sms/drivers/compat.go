// Package drivers contains optional cloud SMS drivers (Aliyun, Tencent,
// Huawei). Driver files are isolated by fine-grained build tags and depend only
// on sms/driver, sms/internal/smsutil and config; they never import public sms.
package drivers

import (
	"github.com/yekern/axon/sms/driver"
	"github.com/yekern/axon/sms/internal/smsutil"
)

type (
	Sender         = driver.Sender
	SendRequest    = driver.SendRequest
	SendFailure    = driver.SendFailure
	SendResult     = driver.SendResult
	PartialError   = driver.PartialError
	AllFailedError = driver.AllFailedError
)

var errNoPhones = smsutil.ErrNoPhones

func firstNonEmpty(values ...string) string { return smsutil.FirstNonEmpty(values...) }

func validateParams(req SendRequest) error { return smsutil.ValidateParams(req) }

func paramValues(req SendRequest) []string { return smsutil.ParamValues(req) }

func strVal(p *string) string { return smsutil.StrVal(p) }

func failuresFor(phones []string, code, message string) []SendFailure {
	return smsutil.FailuresFor(phones, code, message)
}

func finalizeSendResult(vendor string, res *SendResult) (*SendResult, error) {
	return smsutil.FinalizeSendResult(vendor, res)
}
