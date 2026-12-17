//go:build !axon_core && !axon_no_sms_aliyun && !axon_no_sms_tencent && !axon_no_sms_huawei

package drivers

import (
	"context"
	"errors"
	"strings"
	"testing"

	dysmsapi "github.com/alibabacloud-go/dysmsapi-20170525/v4/client"
	"github.com/alibabacloud-go/tea/tea"
	huaweiModel "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1/model"
	tencentSms "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms/v20210111"
)

func TestTencentResultContractFixtures(t *testing.T) {
	ctx := context.Background()
	s := &tencentSender{api: &fakeTencentAPI{}, sdkAppID: "1400", defaultSign: "【Axon】"}
	req := SendRequest{Phones: []string{"13800000000", "13900000000"}, TemplateID: "T1"}

	cases := []struct {
		name          string
		statuses      []*tencentSms.SendStatus
		wantSuccess   int
		wantFail      int
		wantPartial   bool
		wantAllFailed bool
		wantFailCode  string
	}{
		{
			name: "all_success",
			statuses: []*tencentSms.SendStatus{
				{Code: new("Ok"), PhoneNumber: new("13800000000")},
				{Code: new("Ok"), PhoneNumber: new("13900000000")},
			},
			wantSuccess: 2,
		},
		{
			name: "partial_failure",
			statuses: []*tencentSms.SendStatus{
				{Code: new("Ok"), PhoneNumber: new("13800000000")},
				{Code: new("LimitExceeded"), Message: new("rate limited")},
			},
			wantSuccess:  1,
			wantFail:     1,
			wantPartial:  true,
			wantFailCode: "LimitExceeded",
		},
		{
			name: "all_failed",
			statuses: []*tencentSms.SendStatus{
				{Code: new("LimitExceeded")},
				{Code: new("InvalidParameter")},
			},
			wantFail:      2,
			wantAllFailed: true,
			wantFailCode:  "LimitExceeded",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := s.api.(*fakeTencentAPI)
			api.resp = &tencentSms.SendSmsResponse{Response: &tencentSms.SendSmsResponseParams{
				RequestId: new("req"), SendStatusSet: tc.statuses,
			}}
			res, err := s.Send(ctx, req)
			if res == nil {
				t.Fatal("SendResult is nil")
			}
			if res.Success != tc.wantSuccess || res.Fail != tc.wantFail {
				t.Fatalf("result = %+v, want success=%d fail=%d", res, tc.wantSuccess, tc.wantFail)
			}
			var partial *PartialError
			var allFailed *AllFailedError
			switch {
			case tc.wantPartial:
				if !errors.As(err, &partial) || partial.Result != res {
					t.Fatalf("err = %v, want PartialError with Result", err)
				}
			case tc.wantAllFailed:
				if !errors.As(err, &allFailed) || allFailed.Result != res {
					t.Fatalf("err = %v, want AllFailedError with Result", err)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			}
			if tc.wantFail > 0 {
				if len(res.Failures) != tc.wantFail {
					t.Fatalf("Failures = %+v, want %d", res.Failures, tc.wantFail)
				}
				if res.Failures[0].Code != tc.wantFailCode {
					t.Fatalf("failure code = %q, want %q", res.Failures[0].Code, tc.wantFailCode)
				}
			}
		})
	}
}

func TestHuaweiResultContractFixtures(t *testing.T) {
	ctx := context.Background()
	s := &huaweiSender{api: &fakeHuaweiAPI{}, sender: "1069", defaultSign: "【Axon】"}
	req := SendRequest{Phones: []string{"13800000000", "13900000000"}, TemplateID: "T1"}

	cases := []struct {
		name          string
		statuses      []huaweiModel.SmsId
		topCode       string
		topDesc       string
		wantSuccess   int
		wantFail      int
		wantPartial   bool
		wantAllFailed bool
		wantFailCode  string
	}{
		{
			name: "all_success",
			statuses: []huaweiModel.SmsId{
				{SmsMsgId: new("m1"), Status: new("000000"), OriginTo: new("13800000000")},
				{SmsMsgId: new("m2"), Status: new("000000"), OriginTo: new("13900000000")},
			},
			wantSuccess: 2,
		},
		{
			name: "partial_failure",
			statuses: []huaweiModel.SmsId{
				{SmsMsgId: new("m1"), Status: new("000000")},
				{SmsMsgId: new("m2"), Status: new("E000001")},
			},
			wantSuccess:  1,
			wantFail:     1,
			wantPartial:  true,
			wantFailCode: "E000001",
		},
		{
			name: "all_failed",
			statuses: []huaweiModel.SmsId{
				{SmsMsgId: new("m1"), Status: new("E000001")},
				{SmsMsgId: new("m2"), Status: new("E000002")},
			},
			wantFail:      2,
			wantAllFailed: true,
			wantFailCode:  "E000001",
		},
		{
			name:          "vendor_rejected_batch",
			topCode:       "E000000",
			topDesc:       "system error",
			wantFail:      2,
			wantAllFailed: true,
			wantFailCode:  "E000000",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &huaweiModel.BatchSendSmsResponse{Code: new("000000"), Description: new("Success")}
			if tc.statuses != nil {
				statuses := append([]huaweiModel.SmsId(nil), tc.statuses...)
				resp.Result = &statuses
			}
			if tc.topCode != "" {
				resp.Code = new(tc.topCode)
				resp.Description = new(tc.topDesc)
			}
			api := s.api.(*fakeHuaweiAPI)
			api.resp = resp
			res, err := s.Send(ctx, req)
			if res == nil {
				t.Fatal("SendResult is nil")
			}
			if res.Success != tc.wantSuccess || res.Fail != tc.wantFail {
				t.Fatalf("result = %+v, want success=%d fail=%d", res, tc.wantSuccess, tc.wantFail)
			}
			var partial *PartialError
			var allFailed *AllFailedError
			switch {
			case tc.wantPartial:
				if !errors.As(err, &partial) || partial.Result != res {
					t.Fatalf("err = %v, want PartialError with Result", err)
				}
			case tc.wantAllFailed:
				if !errors.As(err, &allFailed) || allFailed.Result != res {
					t.Fatalf("err = %v, want AllFailedError with Result", err)
				}
				if !strings.Contains(err.Error(), tc.wantFailCode) {
					t.Fatalf("err = %v, want code %q", err, tc.wantFailCode)
				}
			default:
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			}
			if tc.wantFail > 0 {
				if len(res.Failures) != tc.wantFail {
					t.Fatalf("Failures = %+v, want %d", res.Failures, tc.wantFail)
				}
				if res.Failures[0].Code != tc.wantFailCode {
					t.Fatalf("failure code = %q, want %q", res.Failures[0].Code, tc.wantFailCode)
				}
			}
		})
	}
}

func TestAliyunResultContractFixtures(t *testing.T) {
	ctx := context.Background()
	s := &aliyunSender{api: &fakeAliyunAPI{}, defaultSign: "【Axon】"}
	req := SendRequest{
		Phones:     []string{"13800000000", "13900000000"},
		TemplateID: "SMS_001",
		ParamsMap:  map[string]string{"code": "1234"},
	}

	// All accepted by the synchronous batch API.
	api := s.api.(*fakeAliyunAPI)
	api.resp = &dysmsapi.SendSmsResponse{Body: &dysmsapi.SendSmsResponseBody{
		Code: tea.String("OK"), Message: tea.String("OK"), RequestId: tea.String("req-ok"), BizId: tea.String("biz-ok"),
	}}
	res, err := s.Send(ctx, req)
	if err != nil {
		t.Fatalf("success Send: %v", err)
	}
	if res.Success != 2 || res.Fail != 0 || res.RequestID != "req-ok" || res.BizID != "biz-ok" {
		t.Fatalf("success result = %+v", res)
	}

	// Batch rejection: Aliyun SendSms returns one batch status; it cannot expose
	// per-recipient partial outcomes without receipt queries, so treat it as all
	// failed with Fail/Failures populated.
	api.resp = &dysmsapi.SendSmsResponse{Body: &dysmsapi.SendSmsResponseBody{
		Code: tea.String("isv.BUSINESS_LIMIT_CONTROL"), Message: tea.String("limit"),
		RequestId: tea.String("req-fail"), BizId: tea.String("biz-fail"),
	}}
	res, err = s.Send(ctx, req)
	var allFailed *AllFailedError
	if !errors.As(err, &allFailed) {
		t.Fatalf("batch failure err = %v, want AllFailedError", err)
	}
	if res.RequestID != "req-fail" || res.BizID != "biz-fail" || res.Success != 0 || res.Fail != 2 {
		t.Fatalf("failure result = %+v", res)
	}
	if len(res.Failures) != 2 || res.Failures[0].Code != "isv.BUSINESS_LIMIT_CONTROL" {
		t.Fatalf("failure details = %+v", res.Failures)
	}
	if !strings.Contains(err.Error(), "isv.BUSINESS_LIMIT_CONTROL") {
		t.Fatalf("failure err = %v, want vendor code", err)
	}
}
