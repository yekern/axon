package sms

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tencentSms "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms/v20210111"

	"github.com/yekern/axon/config"
)

// tencentAPI is the narrow SDK surface the tencent sender uses; *tencentSms.Client
// satisfies it and tests inject a fake.
type tencentAPI interface {
	SendSmsWithContext(ctx context.Context, req *tencentSms.SendSmsRequest) (*tencentSms.SendSmsResponse, error)
}

type tencentSender struct {
	api         tencentAPI
	sdkAppID    string
	defaultSign string
}

// tencentDriver registers the Tencent Cloud SMS vendor.
type tencentDriver struct{}

func (tencentDriver) Name() string { return "tencent" }

func (tencentDriver) Open(cfg *config.SmsConfig) (Sender, error) {
	if cfg == nil || cfg.Tencent.SecretID == "" || cfg.Tencent.SecretKey == "" || cfg.Tencent.SdkAppID == "" {
		return nil, errors.New("sms: tencent secret_id, secret_key and sdk_app_id are required")
	}
	region := cfg.Tencent.Region
	if region == "" {
		region = "ap-guangzhou"
	}
	client, err := tencentSms.NewClientWithSecretId(cfg.Tencent.SecretID, cfg.Tencent.SecretKey, region)
	if err != nil {
		return nil, fmt.Errorf("sms: tencent client: %w", err)
	}
	return &tencentSender{
		api:         client,
		sdkAppID:    cfg.Tencent.SdkAppID,
		defaultSign: firstNonEmpty(cfg.DefaultSign, cfg.Tencent.SignName),
	}, nil
}

func (s *tencentSender) Send(ctx context.Context, req SendRequest) (*SendResult, error) {
	if len(req.Phones) == 0 {
		return nil, errNoPhones
	}
	if err := validateParams(req); err != nil {
		return nil, err
	}
	phones := make([]*string, len(req.Phones))
	for i := range req.Phones {
		phones[i] = new(req.Phones[i])
	}
	apiReq := &tencentSms.SendSmsRequest{
		PhoneNumberSet: phones,
		SmsSdkAppId:    new(s.sdkAppID),
		TemplateId:     new(req.TemplateID),
		SignName:       new(firstNonEmpty(req.Sign, s.defaultSign)),
	}
	if params := paramValues(req); len(params) > 0 {
		set := make([]*string, len(params))
		for i := range params {
			set[i] = new(params[i])
		}
		apiReq.TemplateParamSet = set
	}

	resp, err := s.api.SendSmsWithContext(ctx, apiReq)
	if err != nil {
		return nil, fmt.Errorf("sms: tencent send: %w", err)
	}
	if resp == nil || resp.Response == nil {
		return nil, errors.New("sms: tencent send: empty response")
	}
	res := &SendResult{RequestID: strVal(resp.Response.RequestId)}
	var serials []string
	for _, status := range resp.Response.SendStatusSet {
		if status == nil {
			continue
		}
		if strVal(status.Code) == "Ok" {
			res.Success++
		} else {
			res.Fail++
		}
		if sn := strVal(status.SerialNo); sn != "" {
			serials = append(serials, sn)
		}
	}
	res.BizID = strings.Join(serials, ",")
	return res, nil
}
