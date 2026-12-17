//go:build !axon_core && !axon_no_sms_aliyun && !axon_no_sms_tencent && !axon_no_sms_huawei

package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	dysmsapi "github.com/alibabacloud-go/dysmsapi-20170525/v4/client"
	"github.com/alibabacloud-go/tea/tea"
	hwdef "github.com/huaweicloud/huaweicloud-sdk-go-v3/core/def"
	huaweiModel "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1/model"
	tencentSms "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms/v20210111"

	"github.com/yekern/axon/config"
)

type fakeAliyunAPI struct {
	last  *dysmsapi.SendSmsRequest
	resp  *dysmsapi.SendSmsResponse
	err   error
	calls int
}

func (f *fakeAliyunAPI) SendSms(req *dysmsapi.SendSmsRequest) (*dysmsapi.SendSmsResponse, error) {
	f.calls++
	f.last = req
	return f.resp, f.err
}

func TestAliyun(t *testing.T) {
	ctx := context.Background()
	api := &fakeAliyunAPI{resp: &dysmsapi.SendSmsResponse{Body: &dysmsapi.SendSmsResponseBody{
		Code:      tea.String("OK"),
		Message:   tea.String("OK"),
		RequestId: tea.String("req-1"),
		BizId:     tea.String("biz-1"),
	}}}
	s := &aliyunSender{api: api, defaultSign: "【Axon】"}

	res, err := s.Send(ctx, SendRequest{
		Phones:     []string{"13800000000", "13900000000"},
		TemplateID: "SMS_001",
		ParamsMap:  map[string]string{"code": "1234", "min": "5"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.RequestID != "req-1" || res.BizID != "biz-1" || res.Success != 2 || res.Fail != 0 {
		t.Fatalf("result = %+v", res)
	}
	if got := tea.StringValue(api.last.PhoneNumbers); got != "13800000000,13900000000" {
		t.Errorf("PhoneNumbers = %q", got)
	}
	if got := tea.StringValue(api.last.SignName); got != "【Axon】" {
		t.Errorf("SignName = %q, want default sign", got)
	}
	if got := tea.StringValue(api.last.TemplateCode); got != "SMS_001" {
		t.Errorf("TemplateCode = %q", got)
	}
	var param map[string]string
	if err := json.Unmarshal([]byte(tea.StringValue(api.last.TemplateParam)), &param); err != nil {
		t.Fatalf("TemplateParam %q: %v", tea.StringValue(api.last.TemplateParam), err)
	}
	if param["code"] != "1234" || param["min"] != "5" {
		t.Errorf("ParamsMap mapped to %v", param)
	}

	// Ordered Params cannot be mapped to Aliyun's named template variables.
	calls := api.calls
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T", Params: []string{"1234"}}); err == nil ||
		!strings.Contains(err.Error(), "ParamsMap") {
		t.Fatalf("ordered Params = %v, want ParamsMap error", err)
	}
	if api.calls != calls {
		t.Error("aliyun Send called the API despite invalid Params")
	}

	// A canceled context must not trigger a paid send.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Send(cctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v", err)
	}
	if api.calls != calls {
		t.Error("aliyun Send called the API with a canceled context")
	}

	// ParamsMap goes through directly; an explicit Sign overrides the default.
	if _, err := s.Send(ctx, SendRequest{
		Phones:     []string{"13700000000"},
		Sign:       "【Override】",
		TemplateID: "SMS_002",
		ParamsMap:  map[string]string{"code": "42", "name": "bob"},
	}); err != nil {
		t.Fatalf("Send map: %v", err)
	}
	if got := tea.StringValue(api.last.SignName); got != "【Override】" {
		t.Errorf("SignName = %q, want override", got)
	}
	param = nil
	if err := json.Unmarshal([]byte(tea.StringValue(api.last.TemplateParam)), &param); err != nil {
		t.Fatalf("TemplateParam map: %v", err)
	}
	if param["code"] != "42" || param["name"] != "bob" {
		t.Errorf("ParamsMap mapped to %v", param)
	}

	// Vendor error code becomes an error.
	api.resp = &dysmsapi.SendSmsResponse{Body: &dysmsapi.SendSmsResponseBody{
		Code:    tea.String("isv.BUSINESS_LIMIT_CONTROL"),
		Message: tea.String("limit"),
	}}
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil ||
		!strings.Contains(err.Error(), "isv.BUSINESS_LIMIT_CONTROL") {
		t.Fatalf("vendor error = %v", err)
	}

	// Empty phones, empty response, and API error.
	if _, err := s.Send(ctx, SendRequest{TemplateID: "T"}); err == nil {
		t.Error("empty phones should error")
	}
	api.resp = nil
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("nil response should error")
	}
	api.resp = &dysmsapi.SendSmsResponse{}
	api.err = errors.New("boom")
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("API error should propagate")
	}

	// Driver validation + registry.
	if _, err := (&aliyunDriver{}).Open(&config.SmsConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := New(&config.SmsConfig{
		Driver: "aliyun",
		Aliyun: config.AliyunSmsConfig{AccessKeyID: "ak", AccessSecret: "sk"},
	}); err != nil {
		t.Fatalf("New aliyun: %v", err)
	}
}

type fakeTencentAPI struct {
	last *tencentSms.SendSmsRequest
	resp *tencentSms.SendSmsResponse
	err  error
}

func (f *fakeTencentAPI) SendSmsWithContext(_ context.Context, req *tencentSms.SendSmsRequest) (*tencentSms.SendSmsResponse, error) {
	f.last = req
	return f.resp, f.err
}

func TestTencent(t *testing.T) {
	ctx := context.Background()
	api := &fakeTencentAPI{resp: &tencentSms.SendSmsResponse{
		Response: &tencentSms.SendSmsResponseParams{
			RequestId: new("tc-req"),
			SendStatusSet: []*tencentSms.SendStatus{
				{Code: new("Ok"), SerialNo: new("serial-1"), PhoneNumber: new("+8613800000000")},
				{Code: new("LimitExceeded"), SerialNo: new("serial-2")},
			},
		},
	}}
	s := &tencentSender{api: api, sdkAppID: "1400006666", defaultSign: "【Axon】"}

	res, err := s.Send(ctx, SendRequest{
		Phones:     []string{"+8613800000000", "+8613900000000"},
		TemplateID: "123456",
		Params:     []string{"a", "b"},
	})
	var partial *PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("Send error = %v, want *PartialError", err)
	}
	if res.RequestID != "tc-req" || res.Success != 1 || res.Fail != 1 || res.BizID != "serial-1,serial-2" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Failures) != 1 || res.Failures[0].Phone != "+8613900000000" || res.Failures[0].Code != "LimitExceeded" {
		t.Fatalf("failures = %+v", res.Failures)
	}
	if partial.Result != res {
		t.Fatalf("PartialError.Result = %+v, want returned result", partial.Result)
	}
	if got := strVal(api.last.SmsSdkAppId); got != "1400006666" {
		t.Errorf("SmsSdkAppId = %q", got)
	}
	if got := strVal(api.last.TemplateId); got != "123456" {
		t.Errorf("TemplateId = %q", got)
	}
	if got := strVal(api.last.SignName); got != "【Axon】" {
		t.Errorf("SignName = %q, want default sign", got)
	}
	if len(api.last.PhoneNumberSet) != 2 || strVal(api.last.PhoneNumberSet[0]) != "+8613800000000" {
		t.Errorf("PhoneNumberSet = %v", api.last.PhoneNumberSet)
	}
	if len(api.last.TemplateParamSet) != 2 || strVal(api.last.TemplateParamSet[0]) != "a" || strVal(api.last.TemplateParamSet[1]) != "b" {
		t.Errorf("TemplateParamSet = %v", api.last.TemplateParamSet)
	}

	// Subsequent successful single-recipient send.
	api.resp = &tencentSms.SendSmsResponse{Response: &tencentSms.SendSmsResponseParams{
		RequestId: new("tc-req"),
		SendStatusSet: []*tencentSms.SendStatus{
			{Code: new("Ok"), SerialNo: new("serial-ok"), PhoneNumber: new("+8613700000000")},
		},
	}}
	// ParamsMap values are ordered by sorted key for positional vendors.
	if _, err := s.Send(ctx, SendRequest{
		Phones:     []string{"+8613700000000"},
		Sign:       "【Override】",
		TemplateID: "654321",
		ParamsMap:  map[string]string{"b": "2", "a": "1"},
	}); err != nil {
		t.Fatalf("Send map: %v", err)
	}
	if got := strVal(api.last.SignName); got != "【Override】" {
		t.Errorf("SignName = %q, want override", got)
	}
	if len(api.last.TemplateParamSet) != 2 || strVal(api.last.TemplateParamSet[0]) != "1" || strVal(api.last.TemplateParamSet[1]) != "2" {
		t.Errorf("ParamsMap order = %v, want sorted-key values [1 2]", api.last.TemplateParamSet)
	}

	// Errors: empty phones, nil response, API error.
	if _, err := s.Send(ctx, SendRequest{TemplateID: "T"}); err == nil {
		t.Error("empty phones should error")
	}
	api.resp = nil
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("nil response should error")
	}
	api.resp = &tencentSms.SendSmsResponse{}
	api.err = errors.New("boom")
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("API error should propagate")
	}

	// Driver validation + registry.
	if _, err := (&tencentDriver{}).Open(&config.SmsConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := New(&config.SmsConfig{
		Driver: "tencent",
		Tencent: config.TencentSmsConfig{
			SecretID:  "id",
			SecretKey: "key",
			SdkAppID:  "1400006666",
		},
	}); err != nil {
		t.Fatalf("New tencent: %v", err)
	}
}

type fakeHuaweiAPI struct {
	last *huaweiModel.BatchSendSmsRequest
	resp *huaweiModel.BatchSendSmsResponse
	err  error
}

func (f *fakeHuaweiAPI) BatchSendSms(req *huaweiModel.BatchSendSmsRequest) (*huaweiModel.BatchSendSmsResponse, error) {
	f.last = req
	return f.resp, f.err
}

func hwContent(p *hwdef.MultiPart) string {
	if p == nil {
		return ""
	}
	s, _ := p.Content.(string)
	return s
}

func TestHuawei(t *testing.T) {
	ctx := context.Background()
	result := []huaweiModel.SmsId{
		{SmsMsgId: new("hw-1"), Status: new("000000")},
		{SmsMsgId: new("hw-2"), Status: new("E000001")},
	}
	api := &fakeHuaweiAPI{resp: &huaweiModel.BatchSendSmsResponse{
		Code:        new("000000"),
		Description: new("Success"),
		Result:      &result,
	}}
	s := &huaweiSender{api: api, sender: "1069031221280012", defaultSign: "【Axon】"}

	res, err := s.Send(ctx, SendRequest{
		Phones:     []string{"13800000000", "13900000000"},
		TemplateID: "T1",
		Params:     []string{"1234", "5"},
	})
	var partial *PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("Send error = %v, want *PartialError", err)
	}
	if res.Success != 1 || res.Fail != 1 || res.BizID != "hw-1,hw-2" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Failures) != 1 || res.Failures[0].Phone != "13900000000" || res.Failures[0].Code != "E000001" {
		t.Fatalf("failures = %+v", res.Failures)
	}
	body := api.last.Body
	if got := hwContent(body.From); got != "1069031221280012" {
		t.Errorf("from = %q", got)
	}
	if got := hwContent(body.To); got != "13800000000,13900000000" {
		t.Errorf("to = %q", got)
	}
	if got := hwContent(body.TemplateId); got != "T1" {
		t.Errorf("templateId = %q", got)
	}
	if got := hwContent(body.TemplateParas); got != `["1234","5"]` {
		t.Errorf("templateParas = %q", got)
	}
	if got := hwContent(body.Signature); got != "【Axon】" {
		t.Errorf("signature = %q, want default sign", got)
	}

	// Subsequent successful single-recipient send.
	one := []huaweiModel.SmsId{{SmsMsgId: new("hw-ok"), Status: new("000000"), OriginTo: new("13700000000")}}
	api.resp = &huaweiModel.BatchSendSmsResponse{
		Code: new("000000"), Description: new("Success"), Result: &one,
	}
	// ParamsMap values sorted by key; explicit Sign overrides the default.
	if _, err := s.Send(ctx, SendRequest{
		Phones:     []string{"13700000000"},
		Sign:       "【Override】",
		TemplateID: "T2",
		ParamsMap:  map[string]string{"b": "2", "a": "1"},
	}); err != nil {
		t.Fatalf("Send map: %v", err)
	}
	if got := hwContent(api.last.Body.TemplateParas); got != `["1","2"]` {
		t.Errorf("ParamsMap templateParas = %q, want sorted-key values", got)
	}
	if got := hwContent(api.last.Body.Signature); got != "【Override】" {
		t.Errorf("signature = %q, want override", got)
	}

	// A general template without variables omits templateParas.
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T3"}); err != nil {
		t.Fatalf("Send no params: %v", err)
	}
	if api.last.Body.TemplateParas != nil {
		t.Errorf("templateParas = %v, want nil", api.last.Body.TemplateParas)
	}

	// Non-success response code becomes an error.
	api.resp = &huaweiModel.BatchSendSmsResponse{
		Code:        new("E000000"),
		Description: new("system error"),
	}
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil ||
		!strings.Contains(err.Error(), "E000000") {
		t.Fatalf("vendor error = %v", err)
	}

	// Errors: empty phones, nil response, API error.
	if _, err := s.Send(ctx, SendRequest{TemplateID: "T"}); err == nil {
		t.Error("empty phones should error")
	}
	api.resp = nil
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("nil response should error")
	}
	api.resp = &huaweiModel.BatchSendSmsResponse{}
	api.err = errors.New("boom")
	if _, err := s.Send(ctx, SendRequest{Phones: []string{"1"}, TemplateID: "T"}); err == nil {
		t.Error("API error should propagate")
	}

	// Driver validation + registry.
	if _, err := (&huaweiDriver{}).Open(&config.SmsConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := (&huaweiDriver{}).Open(&config.SmsConfig{
		Huawei: config.HuaweiSmsConfig{AccessKey: "ak", SecretKey: "sk"},
	}); err == nil {
		t.Error("Open without sender should error")
	}
	if _, err := New(&config.SmsConfig{
		Driver: "huawei",
		Huawei: config.HuaweiSmsConfig{
			AccessKey: "ak",
			SecretKey: "sk",
			Region:    "cn-north-4",
			Sender:    "1069031221280012",
		},
	}); err != nil {
		t.Fatalf("New huawei: %v", err)
	}
	if _, err := (&huaweiDriver{}).Open(&config.SmsConfig{
		Huawei: config.HuaweiSmsConfig{
			AccessKey: "ak",
			SecretKey: "sk",
			Sender:    "1069031221280012",
			Endpoint:  "https://smsapi.example.com",
		},
	}); err != nil {
		t.Fatalf("Open with endpoint: %v", err)
	}

	// Config-driven sign resolution: [sms] default_sign is the signature name;
	// Huawei.SignID is an ID, not a signature name, and must not be used.
	opened, err := (&huaweiDriver{}).Open(&config.SmsConfig{
		DefaultSign: "【Global】",
		Huawei: config.HuaweiSmsConfig{
			AccessKey: "ak",
			SecretKey: "sk",
			Sender:    "1069031221280012",
			SignID:    "sign-id-123",
		},
	})
	if err != nil {
		t.Fatalf("Open with default sign: %v", err)
	}
	if got := opened.(*huaweiSender).defaultSign; got != "【Global】" {
		t.Fatalf("defaultSign = %q, want 【Global】 (not SignID)", got)
	}
	opened, err = (&huaweiDriver{}).Open(&config.SmsConfig{
		Huawei: config.HuaweiSmsConfig{
			AccessKey: "ak",
			SecretKey: "sk",
			Sender:    "1069031221280012",
			SignID:    "sign-id-123",
		},
	})
	if err != nil {
		t.Fatalf("Open with SignID only: %v", err)
	}
	if got := opened.(*huaweiSender).defaultSign; got != "" {
		t.Fatalf("defaultSign = %q, want empty (SignID is not a signature name)", got)
	}
}

// New is a drivers-package test helper mapping cloud SMS configs without
// importing the public sms facade.
func New(cfg *config.SmsConfig) (Sender, error) {
	switch cfg.Driver {
	case "aliyun":
		return aliyunDriver{}.Open(cfg)
	case "tencent":
		return tencentDriver{}.Open(cfg)
	case "huawei":
		return huaweiDriver{}.Open(cfg)
	default:
		return nil, fmt.Errorf("sms: unsupported test driver %q", cfg.Driver)
	}
}
