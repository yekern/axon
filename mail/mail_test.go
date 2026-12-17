//go:build !axon_core && !axon_no_mail_aliyun && !axon_no_mail_tencent && !axon_no_mail_sendcloud

package mail

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gomail "github.com/wneessen/go-mail"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

type fakeTransport struct {
	msgs    []*gomail.Msg
	ctx     context.Context
	err     error
	callCnt int
}

func (f *fakeTransport) DialAndSendWithContext(ctx context.Context, msgs ...*gomail.Msg) error {
	f.callCnt++
	f.ctx = ctx
	f.msgs = append(f.msgs, msgs...)
	return f.err
}

func TestMessage(t *testing.T) {
	// validateMessage requirements
	if err := validateMessage(Message{Text: "x"}); err == nil {
		t.Error("missing recipients should error")
	}
	if err := validateMessage(Message{To: []string{"a@example.com"}}); err == nil {
		t.Error("missing body should error")
	}
	if err := validateMessage(Message{To: []string{"a@example.com"}, HTML: "<b>x</b>"}); err != nil {
		t.Fatalf("valid message: %v", err)
	}

	// Message maps onto go-mail: headers, reply-to, both bodies, attachments.
	msg := Message{
		From:    "Sender <sender@example.com>",
		To:      []string{"alice@example.com"},
		Cc:      []string{"cc@example.com"},
		Bcc:     []string{"bcc@example.com"},
		Subject: "Hello",
		Text:    "plain body",
		HTML:    "<p>html body</p>",
		ReplyTo: "reply@example.com",
		Headers: map[string]string{"X-Trace": "abc"},
		Attachments: []Attachment{
			{Filename: "report.txt", ContentType: "text/plain", Data: []byte("report")},
			{Filename: "logo.png", ContentType: "image/png", Data: []byte("png"), Inline: true},
		},
	}
	m, err := buildSMTPMessage(msg.From, msg)
	if err != nil {
		t.Fatalf("buildSMTPMessage: %v", err)
	}
	if got := m.GetFrom(); len(got) != 1 || got[0].Address != "sender@example.com" || got[0].Name != "Sender" {
		t.Errorf("from = %v", got)
	}
	if got := m.GetTo(); len(got) != 1 || got[0].Address != "alice@example.com" {
		t.Errorf("to = %v", got)
	}
	if got := m.GetCc(); len(got) != 1 || got[0].Address != "cc@example.com" {
		t.Errorf("cc = %v", got)
	}
	if got := m.GetBcc(); len(got) != 1 || got[0].Address != "bcc@example.com" {
		t.Errorf("bcc = %v", got)
	}
	if got := m.GetReplyTo(); len(got) != 1 || got[0].Address != "reply@example.com" {
		t.Errorf("reply-to = %v", got)
	}
	if got := m.GetGenHeader(gomail.HeaderSubject); len(got) != 1 || got[0] != "Hello" {
		t.Errorf("subject = %v", got)
	}
	if got := m.GetGenHeader(gomail.Header("X-Trace")); len(got) != 1 || got[0] != "abc" {
		t.Errorf("X-Trace header = %v", got)
	}
	if atts := m.GetAttachments(); len(atts) != 1 || atts[0].Name != "report.txt" {
		t.Errorf("attachments = %v", atts)
	}
	if emb := m.GetEmbeds(); len(emb) != 1 || emb[0].Name != "logo.png" {
		t.Errorf("embeds = %v", emb)
	}
	var buf bytes.Buffer
	if _, err := m.Write(&buf); err != nil {
		t.Fatalf("msg.Write: %v", err)
	}
	body := buf.String()
	if !strings.Contains(body, "plain body") || !strings.Contains(body, "html body") {
		t.Errorf("serialized message must contain both bodies:\n%s", body)
	}
	if got := m.GetEmbeds()[0].Header.Get("Content-ID"); got != "<logo.png>" {
		t.Errorf("inline Content-ID = %q, want <logo.png>", got)
	}

	// HTML-only message works too.
	hm, err := buildSMTPMessage("sender@example.com", Message{
		To: []string{"alice@example.com"}, Subject: "s", HTML: "<b>hi</b>",
	})
	if err != nil {
		t.Fatalf("html-only message: %v", err)
	}
	if hm == nil {
		t.Fatal("nil message")
	}
}

func TestSMTP(t *testing.T) {
	ft := &fakeTransport{}
	s := &smtpSender{transport: ft, from: "noreply@example.com"}

	msg := Message{
		To:      []string{"alice@example.com"},
		Subject: "Hi",
		Text:    "hello",
	}
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if ft.callCnt != 1 || len(ft.msgs) != 1 {
		t.Fatalf("transport calls = %d, msgs = %d", ft.callCnt, len(ft.msgs))
	}
	if got := ft.msgs[0].GetFrom(); len(got) == 0 || got[0].Address != "noreply@example.com" {
		t.Errorf("default from = %v", got)
	}

	// Message.From overrides the driver default.
	msg.From = "custom@example.com"
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send override: %v", err)
	}
	if got := ft.msgs[1].GetFrom(); len(got) == 0 || got[0].Address != "custom@example.com" {
		t.Errorf("override from = %v", got)
	}

	// Validation errors do not call the transport.
	if err := s.Send(context.Background(), Message{Text: "x"}); err == nil {
		t.Error("missing recipients should error")
	}
	if err := s.Send(context.Background(), Message{To: []string{"a@example.com"}}); err == nil {
		t.Error("missing body should error")
	}
	if err := (&smtpSender{transport: ft}).Send(context.Background(), Message{
		To: []string{"a@example.com"}, Text: "x",
	}); err == nil {
		t.Error("missing from should error")
	}
	if err := (&smtpSender{transport: ft, from: "not-an-address"}).Send(context.Background(), Message{
		To: []string{"a@example.com"}, Text: "x",
	}); err == nil {
		t.Error("invalid from should error")
	}
	before := ft.callCnt

	// A canceled context must not dial/send.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Send(cctx, msg); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx error = %v", err)
	}
	if ft.callCnt != before {
		t.Error("transport called despite canceled context")
	}

	// Driver validation + registry construction.
	if _, err := (&smtpDriver{}).Open(&config.MailConfig{}); err == nil {
		t.Error("Open without host should error")
	}
	ml, err := (&smtpDriver{}).Open(&config.MailConfig{
		From: "noreply@example.com",
		SMTP: config.SMTPMailConfig{Host: "smtp.example.com", Port: 465, Username: "u", Password: "p", SSL: true},
	})
	if err != nil || ml == nil {
		t.Fatalf("Open smtp = %v, %v", ml, err)
	}
	if _, err := New(&config.MailConfig{
		Driver: "smtp",
		SMTP:   config.SMTPMailConfig{Host: "smtp.example.com", Port: 587},
	}); err != nil {
		t.Fatalf("New smtp: %v", err)
	}

	// Port defaults follow SSL: 465 implicit TLS, 587 STARTTLS; an explicit
	// port is honored.
	for _, tc := range []struct {
		ssl  bool
		port int
		want string
	}{
		{true, 0, "smtp.example.com:465"},
		{false, 0, "smtp.example.com:587"},
		{true, 2465, "smtp.example.com:2465"},
	} {
		ml, err := (&smtpDriver{}).Open(&config.MailConfig{
			SMTP: config.SMTPMailConfig{Host: "smtp.example.com", Port: tc.port, SSL: tc.ssl},
		})
		if err != nil {
			t.Fatalf("Open ssl=%v port=%d: %v", tc.ssl, tc.port, err)
		}
		client, ok := ml.(*smtpSender).transport.(*gomail.Client)
		if !ok {
			t.Fatalf("transport type %T, want *gomail.Client", ml.(*smtpSender).transport)
		}
		if got := client.ServerAddr(); got != tc.want {
			t.Errorf("ssl=%v port=%d ServerAddr = %q, want %q", tc.ssl, tc.port, got, tc.want)
		}
		if got := client.TLSPolicy(); got != gomail.TLSMandatory.String() {
			t.Errorf("ssl=%v TLSPolicy = %q, want %q", tc.ssl, got, gomail.TLSMandatory.String())
		}
	}
}

func initTestLogger(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := logger.Init(config.LogConfig{
		Level:  "info",
		Format: "json",
		Output: "file",
		File:   config.LogFileConfig{Path: path, MaxSize: 10, MaxAge: 1, MaxBackups: 1},
	}); err != nil {
		t.Fatalf("logger.Init: %v", err)
	}
	t.Cleanup(func() {
		logger.Sync()
		_ = logger.Init(config.LogConfig{Level: "error", Format: "console", Output: "stdout"})
	})
	return path
}

func TestLog(t *testing.T) {
	path := initTestLogger(t)
	ctx := context.Background()

	ml, err := New(&config.MailConfig{Driver: "log", From: "noreply@example.com"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	err = ml.Send(ctx, Message{
		To:          []string{"alice@example.com"},
		Subject:     "Welcome",
		Text:        "plain hello",
		HTML:        "<b>html hello</b>",
		Headers:     map[string]string{"X-Trace": "t-1"},
		Attachments: []Attachment{{Filename: "report.txt", Data: []byte("x")}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	logger.Sync()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	got := string(b)
	for _, want := range []string{"noreply@example.com", "alice@example.com", "Welcome", "plain hello", "html hello", "X-Trace", "report.txt"} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}

	// Validation.
	if err := ml.Send(ctx, Message{Text: "x"}); err == nil {
		t.Error("missing recipients should error")
	}
	if err := ml.Send(ctx, Message{To: []string{"a@example.com"}}); err == nil {
		t.Error("missing body should error")
	}

	// Empty driver defaults to log; case-insensitive matching.
	if _, err := New(&config.MailConfig{}); err != nil {
		t.Fatalf("default log driver: %v", err)
	}
	if _, err := New(&config.MailConfig{Driver: " LOG "}); err != nil {
		t.Fatalf("case-insensitive log driver: %v", err)
	}
}

type fakeSender struct{ name string }

func (s fakeSender) Send(context.Context, Message) error { return nil }

type fakeDriver struct {
	name      string
	openedCfg *config.MailConfig
}

func (d *fakeDriver) Name() string { return d.name }
func (d *fakeDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	d.openedCfg = cfg
	return fakeSender{name: d.name}, nil
}

func TestRegistry(t *testing.T) {
	if _, err := New(nil); err == nil {
		t.Fatal("nil config should error")
	}
	if _, err := New(&config.MailConfig{Driver: "nope"}); err == nil {
		t.Fatal("unknown driver should error")
	}

	// Custom driver injection.
	cfg := &config.MailConfig{Driver: "custom"}
	drv := &fakeDriver{name: "custom"}
	ml, err := New(cfg, drv)
	if err != nil {
		t.Fatalf("New custom: %v", err)
	}
	if drv.openedCfg != cfg {
		t.Fatal("custom driver did not receive config")
	}
	if _, ok := ml.(fakeSender); !ok {
		t.Fatalf("custom mailer type %T", ml)
	}

	// Custom driver with a built-in name overrides the built-in; names match
	// case-insensitively.
	if _, ok := mustNew(t, &config.MailConfig{Driver: "log"}, &fakeDriver{name: "LOG"}).(fakeSender); !ok {
		t.Fatal("custom override of log not applied")
	}
	if _, ok := mustNew(t, &config.MailConfig{Driver: "myvendor"}, &fakeDriver{name: "MyVendor"}).(fakeSender); !ok {
		t.Fatal("mixed-case custom driver not selected")
	}

	// All built-in drivers construct with valid configs (no network).
	for name, cfg := range map[string]*config.MailConfig{
		"smtp":      {Driver: "smtp", SMTP: config.SMTPMailConfig{Host: "smtp.example.com", Port: 587}},
		"aliyun":    {Driver: "aliyun", Aliyun: config.AliyunMailConfig{AccessKeyID: "ak", AccessSecret: "sk"}},
		"tencent":   {Driver: "tencent", Tencent: config.TencentMailConfig{SecretID: "id", SecretKey: "key"}},
		"sendcloud": {Driver: "sendcloud", SendCloud: config.SendCloudConfig{APIUser: "u", APIKey: "k"}},
		"log":       {Driver: "log"},
	} {
		if _, err := New(cfg); err != nil {
			t.Errorf("built-in driver %q: %v", name, err)
		}
	}
}

func mustNew(t *testing.T, cfg *config.MailConfig, drivers ...Driver) Mailer {
	t.Helper()
	ml, err := New(cfg, drivers...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return ml
}

func TestProdRejectLog(t *testing.T) {
	if err := CheckProduction(&config.MailConfig{Driver: "log"}, "local"); err != nil {
		t.Fatalf("local log should be allowed: %v", err)
	}
	for _, driver := range []string{"log", "", " LOG "} {
		if err := CheckProduction(&config.MailConfig{Driver: driver}, "production"); err == nil {
			t.Errorf("production %q driver should be rejected", driver)
		}
	}
	for _, driver := range []string{"smtp", "aliyun", "tencent", "sendcloud"} {
		if err := CheckProduction(&config.MailConfig{Driver: driver}, "production"); err != nil {
			t.Errorf("production %q driver should pass: %v", driver, err)
		}
	}
	if err := CheckProduction(nil, "production"); err != nil {
		t.Fatalf("nil config: %v", err)
	}
}
