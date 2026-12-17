package sms

import "github.com/yekern/axon/sms/internal/smsutil"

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
