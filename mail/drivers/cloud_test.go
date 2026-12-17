//go:build !axon_core && !axon_no_mail_aliyun && !axon_no_mail_tencent && !axon_no_mail_sendcloud

package drivers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	aliyunDm "github.com/alibabacloud-go/dm-20151123/v2/client"
	"github.com/alibabacloud-go/tea/dara"
	tencentSes "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002"

	"github.com/yekern/axon/config"
)

type fakeAliyunAPI struct {
	last    *aliyunDm.SingleSendMailRequest
	ctx     context.Context
	runtime *dara.RuntimeOptions
	resp    *aliyunDm.SingleSendMailResponse
	err     error
	calls   int
}

func (f *fakeAliyunAPI) SingleSendMailWithContext(ctx context.Context, req *aliyunDm.SingleSendMailRequest, runtime *dara.RuntimeOptions) (*aliyunDm.SingleSendMailResponse, error) {
	f.calls++
	f.ctx = ctx
	f.runtime = runtime
	f.last = req
	return f.resp, f.err
}

type aliyunCtxKey struct{}

func TestAliyun(t *testing.T) {
	ctx := context.WithValue(context.Background(), aliyunCtxKey{}, "v")
	okResp := &aliyunDm.SingleSendMailResponse{
		StatusCode: new(int32(200)),
		Body: &aliyunDm.SingleSendMailResponseBody{
			EnvId:     new("env-1"),
			RequestId: new("req-1"),
		},
	}
	api := &fakeAliyunAPI{resp: okResp}
	s := &aliyunSender{api: api, accountName: "noreply@example.com", from: "noreply@example.com"}

	err := s.Send(ctx, Message{
		To:      []string{"alice@example.com", "bob@example.com"},
		Bcc:     []string{"bcc@example.com"},
		Subject: "Hi",
		Text:    "plain",
		HTML:    "<b>html</b>",
		ReplyTo: "reply@example.com",
		Headers: map[string]string{"X-Trace": "t1"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if api.ctx == nil || api.ctx.Value(aliyunCtxKey{}) != "v" {
		t.Error("aliyun send did not propagate the caller context")
	}
	if api.runtime == nil {
		t.Error("aliyun send passed nil runtime options")
	}
	req := api.last
	if got := deref(req.AccountName); got != "noreply@example.com" {
		t.Errorf("AccountName = %q", got)
	}
	if req.AddressType == nil || *req.AddressType != 1 {
		t.Errorf("AddressType = %v, want 1", req.AddressType)
	}
	if got := deref(req.ToAddress); got != "alice@example.com,bob@example.com" {
		t.Errorf("ToAddress = %q", got)
	}
	if got := deref(req.BccAddress); got != "bcc@example.com" {
		t.Errorf("BccAddress = %q", got)
	}
	if got := deref(req.Subject); got != "Hi" {
		t.Errorf("Subject = %q", got)
	}
	if got := deref(req.TextBody); got != "plain" {
		t.Errorf("TextBody = %q", got)
	}
	if got := deref(req.HtmlBody); got != "<b>html</b>" {
		t.Errorf("HtmlBody = %q", got)
	}
	if got := deref(req.ReplyAddress); got != "reply@example.com" {
		t.Errorf("ReplyAddress = %q", got)
	}
	if req.ReplyToAddress == nil || !*req.ReplyToAddress {
		t.Errorf("ReplyToAddress = %v, want true", req.ReplyToAddress)
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(deref(req.Headers)), &h); err != nil || h["X-Trace"] != "t1" {
		t.Errorf("Headers = %q (%v)", deref(req.Headers), err)
	}

	// Display name in From maps to FromAlias; the address becomes AccountName.
	if err := s.Send(ctx, Message{
		From: "Sender Name <sender@example.com>", To: []string{"a@example.com"}, Text: "x",
	}); err != nil {
		t.Fatalf("Send display name: %v", err)
	}
	if got := deref(api.last.AccountName); got != "sender@example.com" {
		t.Errorf("AccountName with display name = %q", got)
	}
	if got := deref(api.last.FromAlias); got != "Sender Name" {
		t.Errorf("FromAlias = %q", got)
	}
	// ReplyToAddress is required by the API and must default to false when no
	// ReplyTo is set.
	if api.last.ReplyToAddress == nil || *api.last.ReplyToAddress {
		t.Errorf("ReplyToAddress = %v, want false", api.last.ReplyToAddress)
	}
	if api.last.ReplyAddress != nil {
		t.Errorf("ReplyAddress = %q, want nil", deref(api.last.ReplyAddress))
	}

	// Unsupported / invalid inputs return errors without calling the API.
	calls := api.calls
	cases := []struct {
		name string
		msg  Message
	}{
		{"cc", Message{To: []string{"a@example.com"}, Cc: []string{"c@example.com"}, Text: "x"}},
		{"attachments", Message{To: []string{"a@example.com"}, Text: "x", Attachments: []Attachment{{Filename: "a.txt", Data: []byte("x")}}}},
		{"no to", Message{Bcc: []string{"b@example.com"}, Text: "x"}},
	}
	for _, tc := range cases {
		if err := s.Send(ctx, tc.msg); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Send(cctx, Message{To: []string{"a@example.com"}, Text: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx = %v", err)
	}
	if api.calls != calls {
		t.Errorf("API called %d extra times for invalid requests", api.calls-calls)
	}

	// API error / nil response / non-200 status.
	api.resp = nil
	api.err = errors.New("boom")
	if err := s.Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("API error should propagate")
	}
	api.err = nil
	if err := s.Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("nil response should error")
	}
	api.resp = &aliyunDm.SingleSendMailResponse{
		StatusCode: new(int32(500)),
		Body:       &aliyunDm.SingleSendMailResponseBody{RequestId: new("r")},
	}
	if err := s.Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("non-200 status should error")
	}

	// Driver validation + registry.
	if _, err := (&aliyunDriver{}).Open(&config.MailConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := New(&config.MailConfig{
		Driver: "aliyun",
		Aliyun: config.AliyunMailConfig{AccessKeyID: "ak", AccessSecret: "sk"},
	}); err != nil {
		t.Fatalf("New aliyun: %v", err)
	}
}

type fakeTencentMailAPI struct {
	last  *tencentSes.SendEmailRequest
	resp  *tencentSes.SendEmailResponse
	err   error
	calls int
}

func (f *fakeTencentMailAPI) SendEmailWithContext(_ context.Context, req *tencentSes.SendEmailRequest) (*tencentSes.SendEmailResponse, error) {
	f.calls++
	f.last = req
	return f.resp, f.err
}

func TestTencent(t *testing.T) {
	ctx := context.Background()
	api := &fakeTencentMailAPI{resp: &tencentSes.SendEmailResponse{
		Response: &tencentSes.SendEmailResponseParams{
			MessageId: new("msg-1"),
			RequestId: new("req-1"),
		},
	}}
	s := &tencentSender{api: api, from: "noreply@example.com"}

	err := s.Send(ctx, Message{
		To:      []string{"alice@example.com"},
		Cc:      []string{"cc@example.com"},
		Bcc:     []string{"bcc@example.com"},
		Subject: "Hi",
		Text:    "plain",
		HTML:    "<b>html</b>",
		ReplyTo: "reply@example.com",
		Headers: map[string]string{"X-Trace": "t1"},
		Attachments: []Attachment{
			{Filename: "report.txt", ContentType: "text/plain", Data: []byte("report")},
		},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	req := api.last
	if got := deref(req.FromEmailAddress); got != "noreply@example.com" {
		t.Errorf("FromEmailAddress = %q", got)
	}
	if got := deref(req.Subject); got != "Hi" {
		t.Errorf("Subject = %q", got)
	}
	if len(req.Destination) != 1 || deref(req.Destination[0]) != "alice@example.com" {
		t.Errorf("Destination = %v", req.Destination)
	}
	if len(req.Cc) != 1 || deref(req.Cc[0]) != "cc@example.com" {
		t.Errorf("Cc = %v", req.Cc)
	}
	if len(req.Bcc) != 1 || deref(req.Bcc[0]) != "bcc@example.com" {
		t.Errorf("Bcc = %v", req.Bcc)
	}
	if got := deref(req.ReplyToAddresses); got != "reply@example.com" {
		t.Errorf("ReplyToAddresses = %q", got)
	}
	if req.Simple == nil ||
		deref(req.Simple.Text) != base64.StdEncoding.EncodeToString([]byte("plain")) ||
		deref(req.Simple.Html) != base64.StdEncoding.EncodeToString([]byte("<b>html</b>")) {
		t.Errorf("Simple = %+v, want base64-encoded bodies", req.Simple)
	}
	if len(req.Attachments) != 1 || deref(req.Attachments[0].FileName) != "report.txt" ||
		deref(req.Attachments[0].Content) != base64.StdEncoding.EncodeToString([]byte("report")) {
		t.Errorf("Attachments = %+v", req.Attachments)
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(deref(req.SmtpHeaders)), &h); err != nil || h["X-Trace"] != "t1" {
		t.Errorf("SmtpHeaders = %q (%v)", deref(req.SmtpHeaders), err)
	}

	// Explicit From overrides the default.
	if err := s.Send(ctx, Message{From: "custom@example.com", To: []string{"a@example.com"}, Text: "x"}); err != nil {
		t.Fatalf("Send override: %v", err)
	}
	if got := deref(api.last.FromEmailAddress); got != "custom@example.com" {
		t.Errorf("override FromEmailAddress = %q", got)
	}

	// Canceled context does not call the API.
	calls := api.calls
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Send(cctx, Message{To: []string{"a@example.com"}, Text: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx = %v", err)
	}
	if api.calls != calls {
		t.Error("API called with canceled context")
	}

	// Errors: missing from, API error, nil response.
	if err := (&tencentSender{api: api}).Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("missing from should error")
	}
	api.resp = nil
	api.err = errors.New("boom")
	if err := s.Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("API error should propagate")
	}
	api.err = nil
	if err := s.Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("nil response should error")
	}

	// Driver validation + registry.
	if _, err := (&tencentDriver{}).Open(&config.MailConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := New(&config.MailConfig{
		Driver:  "tencent",
		Tencent: config.TencentMailConfig{SecretID: "id", SecretKey: "key"},
	}); err != nil {
		t.Fatalf("New tencent: %v", err)
	}
}

func TestSendCloud(t *testing.T) {
	ctx := context.Background()

	// Form-encoded send without attachments.
	var mu sync.Mutex
	var gotForm map[string]string
	var gotContentType string
	var failResult bool
	var httpFail bool
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		ct := r.Header.Get("Content-Type")
		mu.Lock()
		gotContentType = ct
		mu.Unlock()
		mu.Lock()
		fail := failResult
		httpErr := httpFail
		mu.Unlock()
		if httpErr {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		captured := map[string]string{}
		if strings.HasPrefix(ct, "multipart/form-data") {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("ParseMultipartForm: %v", err)
				w.WriteHeader(400)
				return
			}
			for k, v := range r.MultipartForm.Value {
				captured[k] = strings.Join(v, ";")
			}
			file, hdr, err := r.FormFile("attachments")
			if err == nil {
				b, _ := io.ReadAll(file)
				captured["attachment_name"] = hdr.Filename
				captured["attachment_data"] = string(b)
			}
		} else {
			if err := r.ParseForm(); err != nil {
				t.Errorf("ParseForm: %v", err)
				w.WriteHeader(400)
				return
			}
			for k, v := range r.PostForm {
				captured[k] = strings.Join(v, ";")
			}
		}
		mu.Lock()
		gotForm = captured
		mu.Unlock()
		if fail {
			_, _ = w.Write([]byte(`{"result":false,"statusCode":40001,"message":"bad request"}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":true,"statusCode":200,"message":"ok","info":{"emailId":"e1"}}`))
	}))
	defer srv.Close()

	s := &sendcloudSender{
		apiUser:  "user",
		apiKey:   "key",
		from:     "noreply@example.com",
		endpoint: srv.URL,
		client:   srv.Client(),
	}

	err := s.Send(ctx, Message{
		From:    "Sender Name <sender@example.com>",
		To:      []string{"alice@example.com", "bob@example.com"},
		Cc:      []string{"cc@example.com"},
		Bcc:     []string{"bcc@example.com"},
		Subject: "Hi",
		Text:    "plain",
		HTML:    "<b>html</b>",
		ReplyTo: "reply@example.com",
		Headers: map[string]string{"X-Trace": "t1"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	mu.Lock()
	ct := gotContentType
	form := gotForm
	mu.Unlock()
	if !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		t.Errorf("Content-Type = %q", ct)
	}
	for k, want := range map[string]string{
		"apiUser":  "user",
		"apiKey":   "key",
		"from":     "sender@example.com",
		"fromName": "Sender Name",
		"to":       "alice@example.com;bob@example.com",
		"cc":       "cc@example.com",
		"bcc":      "bcc@example.com",
		"subject":  "Hi",
		"html":     "<b>html</b>",
		"plain":    "plain",
		"replyTo":  "reply@example.com",
	} {
		if form[k] != want {
			t.Errorf("form[%q] = %q, want %q", k, form[k], want)
		}
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(form["headers"]), &h); err != nil || h["X-Trace"] != "t1" {
		t.Errorf("headers = %q (%v)", form["headers"], err)
	}

	// Attachments switch the request to multipart/form-data.
	if err := s.Send(ctx, Message{
		From:    "noreply@example.com",
		To:      []string{"alice@example.com"},
		Subject: "File",
		HTML:    "<b>file</b>",
		Attachments: []Attachment{
			{Filename: "report.txt", ContentType: "text/plain", Data: []byte("report-body")},
		},
	}); err != nil {
		t.Fatalf("Send attachment: %v", err)
	}
	mu.Lock()
	ct = gotContentType
	form = gotForm
	mu.Unlock()
	if !strings.HasPrefix(ct, "multipart/form-data") {
		t.Errorf("Content-Type = %q, want multipart", ct)
	}
	if form["attachment_name"] != "report.txt" || form["attachment_data"] != "report-body" {
		t.Errorf("attachment form = %v", form)
	}
	if form["from"] != "noreply@example.com" || form["subject"] != "File" {
		t.Errorf("multipart fields = %v", form)
	}

	// SendCloud result=false is an error.
	mu.Lock()
	failResult = true
	mu.Unlock()
	if err := s.Send(ctx, Message{From: "noreply@example.com", To: []string{"a@example.com"}, Text: "x"}); err == nil ||
		!strings.Contains(err.Error(), "bad request") {
		t.Fatalf("result=false error = %v", err)
	}
	mu.Lock()
	failResult = false
	mu.Unlock()

	// HTTP failure is an error.
	mu.Lock()
	httpFail = true
	mu.Unlock()
	if err := s.Send(ctx, Message{From: "noreply@example.com", To: []string{"a@example.com"}, Text: "x"}); err == nil ||
		!strings.Contains(err.Error(), "502") {
		t.Fatalf("HTTP 502 error = %v", err)
	}
	mu.Lock()
	httpFail = false
	mu.Unlock()

	// Canceled context does not hit the server; missing from is rejected.
	before := calls.Load()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Send(cctx, Message{From: "noreply@example.com", To: []string{"a@example.com"}, Text: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx = %v", err)
	}
	if calls.Load() != before {
		t.Error("SendCloud called with canceled context")
	}
	if err := (&sendcloudSender{apiUser: "u", apiKey: "k", endpoint: srv.URL, client: srv.Client()}).
		Send(ctx, Message{To: []string{"a@example.com"}, Text: "x"}); err == nil {
		t.Error("missing from should error")
	}

	// Driver validation + registry.
	if _, err := (&sendcloudDriver{}).Open(&config.MailConfig{}); err == nil {
		t.Error("Open without credentials should error")
	}
	if _, err := New(&config.MailConfig{
		Driver:    "sendcloud",
		SendCloud: config.SendCloudConfig{APIUser: "u", APIKey: "k"},
	}); err != nil {
		t.Fatalf("New sendcloud: %v", err)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// New is a drivers-package test helper mapping cloud mail configs without
// importing the public mail facade.
func New(cfg *config.MailConfig) (Mailer, error) {
	switch cfg.Driver {
	case "aliyun":
		return aliyunDriver{}.Open(cfg)
	case "tencent":
		return tencentDriver{}.Open(cfg)
	case "sendcloud":
		return sendcloudDriver{}.Open(cfg)
	default:
		return nil, fmt.Errorf("mail: unsupported test driver %q", cfg.Driver)
	}
}
