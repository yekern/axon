//go:build (!axon_core && !axon_no_sms_huawei) || axon_sms_huawei

package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	hwdef "github.com/huaweicloud/huaweicloud-sdk-go-v3/core/def"
	huaweiSms "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1"
	huaweiModel "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1/model"
	huaweiRegion "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1/region"

	"github.com/yekern/axon/config"
)

// huaweiAPI is the narrow SDK surface the huawei sender uses;
// *huaweiSms.SMSApiClient satisfies it and tests inject a fake.
type huaweiAPI interface {
	BatchSendSms(req *huaweiModel.BatchSendSmsRequest) (*huaweiModel.BatchSendSmsResponse, error)
}

type huaweiSender struct {
	api         huaweiAPI
	sender      string
	defaultSign string
}

// huaweiDriver registers the Huawei Cloud Message & SMS vendor (smsapi v1).
type huaweiDriver struct{}

func (huaweiDriver) Name() string { return "huawei" }

func (huaweiDriver) Open(cfg *config.SmsConfig) (Sender, error) {
	if cfg == nil || cfg.Huawei.AccessKey == "" || cfg.Huawei.SecretKey == "" {
		return nil, errors.New("sms: huawei access_key and secret_key are required")
	}
	if cfg.Huawei.Sender == "" {
		return nil, errors.New("sms: huawei sender is required")
	}
	endpoint := cfg.Huawei.Endpoint
	if endpoint == "" {
		regionID := cfg.Huawei.Region
		if regionID == "" {
			regionID = "cn-north-4"
		}
		reg, err := huaweiRegion.SafeValueOf(regionID)
		if err != nil {
			return nil, fmt.Errorf("sms: huawei region %q: %w", regionID, err)
		}
		if len(reg.Endpoints) == 0 {
			return nil, fmt.Errorf("sms: huawei region %q has no endpoint", regionID)
		}
		endpoint = reg.Endpoints[0]
	}
	cred := huaweiSms.NewSMSApiCredentialsBuilder().
		WithAk(cfg.Huawei.AccessKey).
		WithSk(cfg.Huawei.SecretKey).
		Build()
	hc, err := huaweiSms.SMSApiClientBuilder().
		WithCredential(cred).
		WithEndpoint(endpoint).
		SafeBuild()
	if err != nil {
		return nil, fmt.Errorf("sms: huawei client: %w", err)
	}
	return &huaweiSender{
		api:    huaweiSms.NewSMSApiClient(hc),
		sender: cfg.Huawei.Sender,
		// Huawei identifies the signature by channel number (from/sender); the
		// optional signature field takes a signature *name*. Huawei.SignID is a
		// signature ID (not the sign content), so only [sms] default_sign is
		// used as the vendor fallback.
		defaultSign: cfg.DefaultSign,
	}, nil
}

func (s *huaweiSender) Send(ctx context.Context, req SendRequest) (*SendResult, error) {
	if len(req.Phones) == 0 {
		return nil, errNoPhones
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateParams(req); err != nil {
		return nil, err
	}
	body := &huaweiModel.BatchSendSmsRequestBody{
		From:       hwdef.NewMultiPart(s.sender),
		To:         hwdef.NewMultiPart(strings.Join(req.Phones, ",")),
		TemplateId: hwdef.NewMultiPart(req.TemplateID),
	}
	if params := paramValues(req); len(params) > 0 {
		paras, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("sms: huawei template params: %w", err)
		}
		body.TemplateParas = hwdef.NewMultiPart(string(paras))
	}
	if sign := firstNonEmpty(req.Sign, s.defaultSign); sign != "" {
		body.Signature = hwdef.NewMultiPart(sign)
	}

	resp, err := s.api.BatchSendSms(&huaweiModel.BatchSendSmsRequest{Body: body})
	if err != nil {
		return nil, fmt.Errorf("sms: huawei send: %w", err)
	}
	if resp == nil {
		return nil, errors.New("sms: huawei send: empty response")
	}
	if code := strVal(resp.Code); code != "" && code != "000000" {
		desc := strVal(resp.Description)
		res := &SendResult{
			Fail:     len(req.Phones),
			Failures: failuresFor(req.Phones, code, desc),
		}
		return finalizeSendResult("huawei", res)
	}
	res := &SendResult{}
	var statuses []huaweiModel.SmsId
	if resp.Result != nil {
		statuses = *resp.Result
	}
	var ids []string
	for i, item := range statuses {
		phone := ""
		if i < len(req.Phones) {
			phone = req.Phones[i]
		}
		if origin := strVal(item.OriginTo); origin != "" {
			phone = origin
		}
		code := strVal(item.Status)
		if code == "000000" {
			res.Success++
		} else {
			res.Fail++
			msg := ""
			if code == "" {
				code = "MissingStatus"
				msg = "vendor status missing"
			}
			res.Failures = append(res.Failures, SendFailure{Phone: phone, Code: code, Message: msg})
		}
		if id := strVal(item.SmsMsgId); id != "" {
			ids = append(ids, id)
		}
	}
	for i := len(statuses); i < len(req.Phones); i++ {
		res.Fail++
		res.Failures = append(res.Failures, SendFailure{
			Phone: req.Phones[i], Code: "MissingStatus", Message: "vendor response missing status",
		})
	}
	res.BizID = strings.Join(ids, ",")
	return finalizeSendResult("huawei", res)
}
