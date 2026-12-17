//go:build (!axon_core && !axon_no_sms_aliyun) || axon_sms_aliyun

package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	dysmsapi "github.com/alibabacloud-go/dysmsapi-20170525/v4/client"
	"github.com/alibabacloud-go/tea/tea"

	"github.com/yekern/axon/config"
)

// aliyunAPI is the narrow SDK surface the aliyun sender uses; *dysmsapi.Client
// satisfies it and tests inject a fake.
type aliyunAPI interface {
	SendSms(req *dysmsapi.SendSmsRequest) (*dysmsapi.SendSmsResponse, error)
}

type aliyunSender struct {
	api         aliyunAPI
	defaultSign string
}

// aliyunDriver registers the Aliyun SMS vendor.
type aliyunDriver struct{}

func (aliyunDriver) Name() string { return "aliyun" }

func (aliyunDriver) Open(cfg *config.SmsConfig) (Sender, error) {
	if cfg == nil || cfg.Aliyun.AccessKeyID == "" || cfg.Aliyun.AccessSecret == "" {
		return nil, errors.New("sms: aliyun access_key_id and access_secret are required")
	}
	endpoint := cfg.Aliyun.Endpoint
	if endpoint == "" {
		endpoint = "dysmsapi.aliyuncs.com"
	}
	oc := &openapi.Config{}
	oc.SetAccessKeyId(cfg.Aliyun.AccessKeyID)
	oc.SetAccessKeySecret(cfg.Aliyun.AccessSecret)
	oc.SetEndpoint(endpoint)
	// Explicit HTTP bounds (the SDK default is no timeout).
	oc.SetConnectTimeout(10000)
	oc.SetReadTimeout(30000)
	client, err := dysmsapi.NewClient(oc)
	if err != nil {
		return nil, fmt.Errorf("sms: aliyun client: %w", err)
	}
	return &aliyunSender{
		api:         client,
		defaultSign: firstNonEmpty(cfg.DefaultSign, cfg.Aliyun.SignName),
	}, nil
}

func (s *aliyunSender) Send(ctx context.Context, req SendRequest) (*SendResult, error) {
	if len(req.Phones) == 0 {
		return nil, errNoPhones
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateParams(req); err != nil {
		return nil, err
	}
	// Aliyun template variables are named (${name}); ordered Params cannot be
	// mapped to valid keys, so require ParamsMap.
	if len(req.ParamsMap) == 0 && len(req.Params) > 0 {
		return nil, errors.New("sms: aliyun template params are named; use ParamsMap")
	}
	sign := firstNonEmpty(req.Sign, s.defaultSign)
	apiReq := &dysmsapi.SendSmsRequest{
		PhoneNumbers: tea.String(strings.Join(req.Phones, ",")),
		SignName:     tea.String(sign),
		TemplateCode: tea.String(req.TemplateID),
	}
	if len(req.ParamsMap) > 0 {
		param, err := json.Marshal(req.ParamsMap)
		if err != nil {
			return nil, fmt.Errorf("sms: aliyun template param: %w", err)
		}
		apiReq.TemplateParam = tea.String(string(param))
	}
	resp, err := s.api.SendSms(apiReq)
	if err != nil {
		return nil, fmt.Errorf("sms: aliyun send: %w", err)
	}
	if resp == nil || resp.Body == nil {
		return nil, errors.New("sms: aliyun send: empty response")
	}
	requestID := tea.StringValue(resp.Body.RequestId)
	bizID := tea.StringValue(resp.Body.BizId)
	if code := tea.StringValue(resp.Body.Code); code != "OK" {
		msg := tea.StringValue(resp.Body.Message)
		res := &SendResult{
			RequestID: requestID,
			BizID:     bizID,
			Fail:      len(req.Phones),
			Failures:  failuresFor(req.Phones, code, msg),
		}
		return finalizeSendResult("aliyun", res)
	}
	// The synchronous Aliyun batch API returns one status for the whole
	// PhoneNumbers request; partial per-recipient outcomes are exposed only via
	// the receipt query API, so a Code=OK batch is treated as fully accepted.
	return finalizeSendResult("aliyun", &SendResult{
		RequestID: requestID,
		BizID:     bizID,
		Success:   len(req.Phones),
	})
}
