package sms

import (
	"context"
	"fmt"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// logDriver registers the local-development log sender.
type logDriver struct{}

func (logDriver) Name() string { return "log" }

func (logDriver) Open(cfg *config.SmsConfig) (Sender, error) {
	sign := ""
	if cfg != nil {
		sign = cfg.DefaultSign
	}
	return &logSender{defaultSign: sign}, nil
}

// logSender logs messages to the unified logger instead of sending them. It is
// for local development only; CheckProduction rejects it in production.
type logSender struct {
	defaultSign string
}

func (s *logSender) Send(ctx context.Context, req SendRequest) (*SendResult, error) {
	if len(req.Phones) == 0 {
		return nil, fmt.Errorf("sms: no recipient phones")
	}
	if err := validateParams(req); err != nil {
		return nil, err
	}
	sign := req.Sign
	if sign == "" {
		sign = s.defaultSign
	}
	fields := []zap.Field{
		zap.Strings("phones", req.Phones),
		zap.String("sign", sign),
		zap.String("template_id", req.TemplateID),
	}
	if len(req.Params) > 0 {
		fields = append(fields, zap.Strings("params", req.Params))
	}
	if len(req.ParamsMap) > 0 {
		fields = append(fields, zap.Any("params_map", req.ParamsMap))
	}
	logger.WithContext(ctx).Info("sms: log sender", fields...)
	return &SendResult{Success: len(req.Phones)}, nil
}
