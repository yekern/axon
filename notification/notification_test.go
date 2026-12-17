package notification

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/sms"
)

type stubMailer struct {
	mu    sync.Mutex
	calls []mail.Message
	err   error
}

func (s *stubMailer) Send(_ context.Context, msg mail.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, msg)
	return s.err
}

func (s *stubMailer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

type stubSMS struct {
	mu    sync.Mutex
	calls []sms.SendRequest
	err   error
}

func (s *stubSMS) Send(_ context.Context, req sms.SendRequest) (*sms.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, req)
	if s.err != nil {
		return nil, s.err
	}
	return &sms.SendResult{Success: len(req.Phones)}, nil
}

func (s *stubSMS) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

type wsCall struct {
	userID string
	data   []byte
}

type stubWS struct {
	mu    sync.Mutex
	calls []wsCall
}

func (s *stubWS) SendToUser(userID string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, wsCall{userID: userID, data: append([]byte(nil), data...)})
}

func (s *stubWS) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

type stubQueue struct {
	mu             sync.Mutex
	topic          string
	msg            *queue.Message
	publishErr     error
	consumeCalls   int
	consumeCtx     context.Context
	consumeTopic   string
	consumeGroup   string
	consumeHandler queue.Handler
}

func (q *stubQueue) Publish(_ context.Context, topic string, msg *queue.Message, _ ...queue.PublishOption) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.topic = topic
	q.msg = msg
	return q.publishErr
}

func (q *stubQueue) Consume(ctx context.Context, topic, group string, handler queue.Handler, _ ...queue.ConsumeOption) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.consumeCalls++
	q.consumeCtx = ctx
	q.consumeTopic = topic
	q.consumeGroup = group
	q.consumeHandler = handler
	return nil
}

func (q *stubQueue) Close() error { return nil }

type testNotification struct {
	channels  []string
	mailMsg   *mail.Message
	smsReq    *sms.SendRequest
	wsUser    string
	wsPayload any

	mailCalls int
	smsCalls  int
	wsCalls   int
}

func (n *testNotification) Channels() []string { return n.channels }

func (n *testNotification) Mail() *mail.Message {
	n.mailCalls++
	return n.mailMsg
}

func (n *testNotification) Sms() *sms.SendRequest {
	n.smsCalls++
	return n.smsReq
}

func (n *testNotification) Ws() (string, any) {
	n.wsCalls++
	return n.wsUser, n.wsPayload
}

func TestSend(t *testing.T) {
	ctx := context.Background()

	var nilNotifier *Notifier
	if err := nilNotifier.Send(ctx, &testNotification{channels: []string{"mail"}}); err == nil {
		t.Fatal("nil notifier should error")
	}

	ml := &stubMailer{}
	n := &Notifier{mailer: ml}
	if err := n.Send(ctx, nil); err == nil {
		t.Fatal("nil notification should error")
	}

	// Empty channels is a no-op.
	empty := &testNotification{}
	if err := n.Send(ctx, empty); err != nil {
		t.Fatalf("empty channels: %v", err)
	}

	// Case/whitespace-normalized channel name; only mail accessor is called.
	msg := &mail.Message{To: []string{"a@example.com"}, Subject: "Hi", Text: "body"}
	ntf := &testNotification{channels: []string{" MAIL "}, mailMsg: msg}
	if err := n.Send(ctx, ntf); err != nil {
		t.Fatalf("Send mail: %v", err)
	}
	if ml.count() != 1 {
		t.Fatalf("mailer calls = %d, want 1", ml.count())
	}
	if got := ml.calls[0]; got.Subject != "Hi" || !reflect.DeepEqual(got.To, []string{"a@example.com"}) {
		t.Fatalf("mail message = %+v", got)
	}
	if ntf.mailCalls != 1 || ntf.smsCalls != 0 || ntf.wsCalls != 0 {
		t.Fatalf("accessor calls mail=%d sms=%d ws=%d", ntf.mailCalls, ntf.smsCalls, ntf.wsCalls)
	}

	// Duplicate channel names (case/whitespace variants) dispatch once.
	dup := &testNotification{channels: []string{"mail", " MAIL "}, mailMsg: msg}
	if err := n.Send(ctx, dup); err != nil {
		t.Fatalf("duplicate channels: %v", err)
	}
	if ml.count() != 2 || dup.mailCalls != 1 {
		t.Fatalf("duplicate channel sent twice: mailer=%d accessor=%d", ml.count(), dup.mailCalls)
	}

	// Missing payload / missing dependency / unknown channel errors.
	if err := n.Send(ctx, &testNotification{channels: []string{"mail"}}); err == nil || !strings.Contains(err.Error(), "payload is nil") {
		t.Fatalf("nil mail payload error = %v", err)
	}
	if err := (&Notifier{}).Send(ctx, &testNotification{channels: []string{"mail"}, mailMsg: msg}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("missing mailer error = %v", err)
	}
	if err := (&Notifier{}).Send(ctx, &testNotification{channels: []string{"sms"}, smsReq: &sms.SendRequest{}}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("missing sms error = %v", err)
	}
	if err := (&Notifier{}).Send(ctx, &testNotification{channels: []string{"ws"}, wsUser: "u1"}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("missing ws error = %v", err)
	}
	if err := n.Send(ctx, &testNotification{channels: []string{"push"}}); err == nil || !strings.Contains(err.Error(), "unsupported channel") {
		t.Fatalf("unknown channel error = %v", err)
	}
}

func TestMultiChannel(t *testing.T) {
	ctx := context.Background()
	ml := &stubMailer{}
	sm := &stubSMS{}
	ws := &stubWS{}
	n := &Notifier{mailer: ml, sms: sm, ws: ws}

	ntf := &testNotification{
		channels:  []string{"mail", "sms", "ws"},
		mailMsg:   &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"},
		smsReq:    &sms.SendRequest{Phones: []string{"13800000000"}, TemplateID: "T1"},
		wsUser:    "u-42",
		wsPayload: map[string]any{"hello": "world"},
	}
	if err := n.Send(ctx, ntf); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if ml.count() != 1 || sm.count() != 1 || ws.count() != 1 {
		t.Fatalf("calls mail=%d sms=%d ws=%d, want 1 each", ml.count(), sm.count(), ws.count())
	}
	if ml.calls[0].Subject != "S" {
		t.Errorf("mail subject = %q", ml.calls[0].Subject)
	}
	if !reflect.DeepEqual(sm.calls[0].Phones, []string{"13800000000"}) || sm.calls[0].TemplateID != "T1" {
		t.Errorf("sms req = %+v", sm.calls[0])
	}
	if ws.calls[0].userID != "u-42" {
		t.Errorf("ws user = %q", ws.calls[0].userID)
	}
	var payload map[string]any
	if err := json.Unmarshal(ws.calls[0].data, &payload); err != nil {
		t.Fatalf("ws payload %q: %v", ws.calls[0].data, err)
	}
	if payload["hello"] != "world" {
		t.Errorf("ws payload = %v", payload)
	}
	if ntf.mailCalls != 1 || ntf.smsCalls != 1 || ntf.wsCalls != 1 {
		t.Errorf("accessor calls mail=%d sms=%d ws=%d", ntf.mailCalls, ntf.smsCalls, ntf.wsCalls)
	}
}

func TestFailIsolate(t *testing.T) {
	ctx := context.Background()
	errMail := errors.New("mail down")
	errSMS := errors.New("sms down")
	ml := &stubMailer{err: errMail}
	sm := &stubSMS{err: errSMS}
	ws := &stubWS{}
	n := &Notifier{mailer: ml, sms: sm, ws: ws}

	ntf := &testNotification{
		channels:  []string{"mail", "sms", "ws"},
		mailMsg:   &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"},
		smsReq:    &sms.SendRequest{Phones: []string{"13800000000"}},
		wsUser:    "u1",
		wsPayload: "ping",
	}
	err := n.Send(ctx, ntf)
	if err == nil {
		t.Fatal("expected aggregated error")
	}
	if !errors.Is(err, errMail) || !errors.Is(err, errSMS) {
		t.Fatalf("aggregated error = %v, want both mail and sms errors", err)
	}
	if ml.count() != 1 || sm.count() != 1 || ws.count() != 1 {
		t.Fatalf("all channels must be attempted: mail=%d sms=%d ws=%d", ml.count(), sm.count(), ws.count())
	}

	// Missing mail dependency fails only the mail channel; sms still delivers.
	sm2 := &stubSMS{}
	n2 := &Notifier{sms: sm2}
	live := &testNotification{
		channels: []string{"mail", "sms"},
		mailMsg:  &mail.Message{To: []string{"a@example.com"}, Text: "T"},
		smsReq:   &sms.SendRequest{Phones: []string{"1"}},
	}
	err = n2.Send(ctx, live)
	if err == nil || !strings.Contains(err.Error(), "mail not configured") {
		t.Fatalf("err = %v, want mail not configured", err)
	}
	if sm2.count() != 1 {
		t.Fatalf("sms not delivered after mail failure: %d", sm2.count())
	}

	// Unsupported channel is isolated too.
	ml3 := &stubMailer{}
	n3 := &Notifier{mailer: ml3}
	err = n3.Send(ctx, &testNotification{channels: []string{"bogus", "mail"}, mailMsg: &mail.Message{To: []string{"x"}, Text: "T"}})
	if err == nil || !strings.Contains(err.Error(), "unsupported channel") || ml3.count() != 1 {
		t.Fatalf("unsupported channel err=%v mail=%d", err, ml3.count())
	}
}

func TestHandleDedupWithoutPersistedHeaders(t *testing.T) {
	ctx := context.Background()
	ml := &stubMailer{err: errors.New("mail down")}
	sm := &stubSMS{}
	q := &stubQueue{}
	dedup, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	n := &Notifier{mailer: ml, sms: sm, queue: q}
	n.SetDedupStore(dedup, time.Hour)

	ntf := &testNotification{
		channels: []string{"mail", "sms"},
		mailMsg:  &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"},
		smsReq:   &sms.SendRequest{Phones: []string{"1"}, TemplateID: "T1"},
	}
	if err := n.SendAsync(ctx, ntf); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	if q.msg == nil || q.msg.ID == "" {
		t.Fatal("SendAsync must assign a stable message ID")
	}
	body := append([]byte(nil), q.msg.Body...)

	// First attempt: mail fails, sms succeeds (recorded in cache).
	if err := n.Handle(ctx, &queue.Message{ID: q.msg.ID, Body: body, Headers: map[string]string{"type": "notification"}}); err == nil {
		t.Fatal("first attempt should return the mail error")
	}
	if sm.count() != 1 || ml.count() != 1 {
		t.Fatalf("first attempt calls mail=%d sms=%d", ml.count(), sm.count())
	}

	// Redelivery from a driver that loses updated headers (NSQ/RocketMQ):
	// freshly decoded message has no axon:notified header and even no ID;
	// the body ID + cache marker must skip the already-delivered sms channel.
	ml.mu.Lock()
	ml.err = nil
	ml.mu.Unlock()
	if err := n.Handle(ctx, &queue.Message{Body: body, Headers: nil}); err != nil {
		t.Fatalf("second attempt: %v", err)
	}
	if sm.count() != 1 {
		t.Fatalf("sms delivered again on retry: calls=%d", sm.count())
	}
	if ml.count() != 2 {
		t.Fatalf("mail not retried after failure: calls=%d", ml.count())
	}

	// A third redelivery must be a no-op for both channels.
	if err := n.Handle(ctx, &queue.Message{Body: body, Headers: nil}); err != nil {
		t.Fatalf("third attempt: %v", err)
	}
	if sm.count() != 1 || ml.count() != 2 {
		t.Fatalf("already delivered notification resent: mail=%d sms=%d", ml.count(), sm.count())
	}
}

func TestAsync(t *testing.T) {
	ctx := context.Background()
	ml := &stubMailer{}
	sm := &stubSMS{}
	ws := &stubWS{}
	q := &stubQueue{}
	n := &Notifier{mailer: ml, sms: sm, ws: ws, queue: q}

	ntf := &testNotification{
		channels: []string{"mail", "sms", "ws"},
		mailMsg: &mail.Message{
			To:          []string{"a@example.com"},
			Subject:     "Async",
			Text:        "body",
			Attachments: []mail.Attachment{{Filename: "a.txt", Data: []byte("abc")}},
		},
		smsReq:    &sms.SendRequest{Phones: []string{"13800000000"}, TemplateID: "T1", ParamsMap: map[string]string{"code": "1234"}},
		wsUser:    "u-7",
		wsPayload: map[string]any{"event": "created"},
	}
	if err := n.SendAsync(ctx, ntf); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	if ml.count() != 0 || sm.count() != 0 || ws.count() != 0 {
		t.Fatal("SendAsync must not dispatch synchronously")
	}
	if q.topic != Topic || q.msg == nil {
		t.Fatalf("published topic=%q msg=%v", q.topic, q.msg)
	}
	if q.msg.Headers["type"] != "notification" {
		t.Errorf("headers = %v", q.msg.Headers)
	}
	var raw map[string]any
	if err := json.Unmarshal(q.msg.Body, &raw); err != nil {
		t.Fatalf("body %q: %v", q.msg.Body, err)
	}
	if _, ok := raw["channels"]; !ok {
		t.Errorf("body missing channels: %v", raw)
	}

	// Consume wires topic/group and the handler; Handle dispatches the queued
	// message and preserves mail/sms/ws payloads through JSON.
	if err := n.Consume(ctx); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if q.consumeCalls != 1 || q.consumeTopic != Topic || q.consumeGroup != ConsumerGroup {
		t.Fatalf("consume = %d topic=%q group=%q", q.consumeCalls, q.consumeTopic, q.consumeGroup)
	}
	if q.consumeHandler == nil {
		t.Fatal("Consume did not register a handler")
	}
	if err := q.consumeHandler(ctx, q.msg); err != nil {
		t.Fatalf("queued handler: %v", err)
	}
	if ml.count() != 1 || sm.count() != 1 || ws.count() != 1 {
		t.Fatalf("async dispatch calls mail=%d sms=%d ws=%d", ml.count(), sm.count(), ws.count())
	}
	gotMail := ml.calls[0]
	if gotMail.Subject != "Async" || len(gotMail.Attachments) != 1 || string(gotMail.Attachments[0].Data) != "abc" {
		t.Errorf("async mail = %+v", gotMail)
	}
	gotSMS := sm.calls[0]
	if gotSMS.TemplateID != "T1" || gotSMS.ParamsMap["code"] != "1234" {
		t.Errorf("async sms = %+v", gotSMS)
	}
	if ws.calls[0].userID != "u-7" {
		t.Errorf("async ws user = %q", ws.calls[0].userID)
	}
	var wsPayload map[string]any
	if err := json.Unmarshal(ws.calls[0].data, &wsPayload); err != nil || wsPayload["event"] != "created" {
		t.Errorf("async ws payload = %s (%v)", ws.calls[0].data, err)
	}

	// Only requested channels evaluate their accessors during serialization.
	ml2 := &stubMailer{}
	sm2 := &stubSMS{}
	q2 := &stubQueue{}
	n2 := &Notifier{mailer: ml2, sms: sm2, queue: q2}
	onlySMS := &testNotification{
		channels: []string{"sms", " SMS "},
		smsReq:   &sms.SendRequest{Phones: []string{"1"}},
	}
	if err := n2.SendAsync(ctx, onlySMS); err != nil {
		t.Fatalf("SendAsync sms only: %v", err)
	}
	if onlySMS.mailCalls != 0 || onlySMS.smsCalls != 1 || onlySMS.wsCalls != 0 {
		t.Fatalf("accessor calls mail=%d sms=%d ws=%d", onlySMS.mailCalls, onlySMS.smsCalls, onlySMS.wsCalls)
	}
	if err := n2.Handle(ctx, q2.msg); err != nil {
		t.Fatalf("Handle sms only: %v", err)
	}
	if sm2.count() != 1 || ml2.count() != 0 {
		t.Fatalf("sms-only dispatch mail=%d sms=%d", ml2.count(), sm2.count())
	}

	// SendAsync validates channels/payloads before publishing instead of
	// enqueueing a message that would dead-letter after retries.
	for _, tc := range []struct {
		name string
		ntf  *testNotification
		want string
	}{
		{"unknown channel", &testNotification{channels: []string{"push"}}, "unsupported channel"},
		{"nil mail payload", &testNotification{channels: []string{"mail"}}, "mail payload is nil"},
		{"nil sms payload", &testNotification{channels: []string{"sms"}}, "sms payload is nil"},
		{"empty ws user", &testNotification{channels: []string{"ws"}, wsPayload: "x"}, "ws user id is empty"},
	} {
		t.Run("async/"+tc.name, func(t *testing.T) {
			qBad := &stubQueue{}
			nBad := &Notifier{queue: qBad}
			err := nBad.SendAsync(ctx, tc.ntf)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if qBad.msg != nil {
				t.Fatalf("invalid notification was published: %+v", qBad.msg)
			}
		})
	}

	// Consume normalizes a nil context instead of panicking in queue drivers.
	qNC := &stubQueue{}
	nNC := &Notifier{queue: qNC}
	if err := nNC.Consume(nil); err != nil {
		t.Fatalf("Consume(nil): %v", err)
	}
	if qNC.consumeCtx == nil {
		t.Fatal("Consume did not normalize nil ctx")
	}

	// Error paths.
	if err := (&Notifier{}).SendAsync(ctx, ntf); err == nil || !strings.Contains(err.Error(), "queue not configured") {
		t.Fatalf("nil queue error = %v", err)
	}
	q3 := &stubQueue{publishErr: errors.New("broker down")}
	n3 := &Notifier{queue: q3}
	if err := n3.SendAsync(ctx, ntf); err == nil || !strings.Contains(err.Error(), "broker down") {
		t.Fatalf("publish error = %v", err)
	}
	q4 := &stubQueue{}
	n4 := &Notifier{queue: q4}
	bad := &testNotification{channels: []string{"ws"}, wsUser: "u1", wsPayload: make(chan int)}
	if err := n4.SendAsync(ctx, bad); err == nil || q4.msg != nil {
		t.Fatalf("unmarshalable ws payload err=%v msg=%v", err, q4.msg)
	}
	if err := n4.Handle(ctx, nil); err == nil {
		t.Fatal("nil queue message should error")
	}
	if err := n4.Handle(ctx, &queue.Message{Body: []byte("not json")}); err == nil {
		t.Fatal("invalid body should error")
	}
	if err := (&Notifier{}).Consume(ctx); err == nil {
		t.Fatal("Consume without queue should error")
	}
}

type scriptedSMS struct {
	mu      sync.Mutex
	calls   []sms.SendRequest
	results []*sms.SendResult
	errs    []error
}

func (s *scriptedSMS) Send(_ context.Context, req sms.SendRequest) (*sms.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := len(s.calls)
	s.calls = append(s.calls, req)
	if idx < len(s.results) {
		var err error
		if idx < len(s.errs) {
			err = s.errs[idx]
		}
		return s.results[idx], err
	}
	return &sms.SendResult{Success: len(req.Phones)}, nil
}

func (s *scriptedSMS) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func TestHandleSMSPartialFailureRetriesWithoutDedup(t *testing.T) {
	ctx := context.Background()
	dedup, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatal(err)
	}
	partial := &sms.SendResult{
		Success: 1,
		Fail:    1,
		Failures: []sms.SendFailure{{
			Phone: "13900000000", Code: "LimitExceeded", Message: "rate limited",
		}},
	}
	sender := &scriptedSMS{
		results: []*sms.SendResult{
			partial,
			{Success: 2},
		},
		errs: []error{
			&sms.PartialError{Vendor: "tencent", Result: partial},
			nil,
		},
	}
	q := &stubQueue{}
	n := &Notifier{sms: sender, queue: q}
	n.SetDedupStore(dedup, time.Hour)
	ntf := &testNotification{
		channels: []string{"sms"},
		smsReq: &sms.SendRequest{
			Phones:     []string{"13800000000", "13900000000"},
			TemplateID: "T1",
		},
	}
	if err := n.SendAsync(ctx, ntf); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	msg := q.msg
	key := "axon:notification:delivered:" + msg.ID + ":sms"

	// Partial failure: channel must fail and must not get a dedup marker/header.
	err = n.Handle(ctx, msg)
	var partialErr *sms.PartialError
	if !errors.As(err, &partialErr) {
		t.Fatalf("first Handle error = %v, want *sms.PartialError", err)
	}
	if sender.count() != 1 {
		t.Fatalf("sms calls after partial failure = %d, want 1", sender.count())
	}
	if dedup.Has(ctx, key) {
		t.Fatal("partial SMS failure wrote a dedup marker")
	}
	if strings.Contains(msg.Headers[notifiedHeader], "sms") {
		t.Fatalf("partial failure marked sms in header: %q", msg.Headers[notifiedHeader])
	}

	// Retry: SMS channel is attempted again and only marked after complete success.
	if err := n.Handle(ctx, msg); err != nil {
		t.Fatalf("retry Handle: %v", err)
	}
	if sender.count() != 2 {
		t.Fatalf("sms calls after retry = %d, want 2", sender.count())
	}
	if !dedup.Has(ctx, key) {
		t.Fatal("successful retry did not write dedup marker")
	}
	if !strings.Contains(msg.Headers[notifiedHeader], "sms") {
		t.Fatalf("successful retry header = %q, want sms notified", msg.Headers[notifiedHeader])
	}
}

func TestSendSMSPartialResultWithoutErrorTreatedAsFailure(t *testing.T) {
	ctx := context.Background()
	sender := &scriptedSMS{
		results: []*sms.SendResult{{
			Success: 1,
			Fail:    1,
			Failures: []sms.SendFailure{{
				Phone: "13900000000", Code: "LimitExceeded",
			}},
		}},
	}
	n := &Notifier{sms: sender}
	ntf := &testNotification{
		channels: []string{"sms"},
		smsReq:   &sms.SendRequest{Phones: []string{"13800000000", "13900000000"}, TemplateID: "T1"},
	}
	err := n.Send(ctx, ntf)
	var partial *sms.PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("Send error = %v, want *sms.PartialError", err)
	}
	if partial.Result == nil || partial.Result.Fail != 1 {
		t.Fatalf("partial error result = %+v", partial.Result)
	}
}

func TestHandleSkipsAlreadyNotifiedChannels(t *testing.T) {
	ctx := context.Background()
	ml := &stubMailer{}
	sm := &stubSMS{err: errors.New("sms down")}
	q := &stubQueue{}
	n := &Notifier{mailer: ml, sms: sm, queue: q}
	ntf := &testNotification{
		channels: []string{"mail", "sms"},
		mailMsg:  &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"},
		smsReq:   &sms.SendRequest{Phones: []string{"1"}},
	}
	if err := n.SendAsync(ctx, ntf); err != nil {
		t.Fatalf("SendAsync: %v", err)
	}
	// First attempt: mail succeeds, sms fails.
	if err := n.Handle(ctx, q.msg); err == nil {
		t.Fatal("partial failure should return an error for retry")
	}
	if ml.count() != 1 || sm.count() != 1 {
		t.Fatalf("first attempt mail=%d sms=%d", ml.count(), sm.count())
	}
	// Retry: mail must not be resent; sms is retried and succeeds.
	sm.err = nil
	if err := n.Handle(ctx, q.msg); err != nil {
		t.Fatalf("retry Handle: %v", err)
	}
	if ml.count() != 1 || sm.count() != 2 {
		t.Fatalf("retry mail=%d sms=%d, want mail=1 sms=2", ml.count(), sm.count())
	}
	if hdr := q.msg.Headers["axon:notified"]; !strings.Contains(hdr, "mail") || !strings.Contains(hdr, "sms") {
		t.Fatalf("notified header = %q", hdr)
	}
}

func TestNotifierWSSenderInterfaceAdapter(t *testing.T) {
	var _ WSSender = (*stubWS)(nil)
	ctx := context.Background()
	ws1 := &stubWS{}
	n := NewWithWS(nil, nil, ws1, nil)
	ntf := &testNotification{channels: []string{"ws"}, wsUser: "u-1", wsPayload: map[string]any{"ok": true}}
	if err := n.Send(ctx, ntf); err != nil {
		t.Fatalf("Send via WSSender: %v", err)
	}
	if ws1.count() != 1 || ws1.calls[0].userID != "u-1" {
		t.Fatalf("ws1 calls = %+v", ws1.calls)
	}

	ws2 := &stubWS{}
	n.RebindWithWS(&stubMailer{}, &stubSMS{}, ws2, nil)
	if err := n.Send(ctx, &testNotification{channels: []string{"ws"}, wsUser: "u-2", wsPayload: "x"}); err != nil {
		t.Fatalf("Send after RebindWithWS: %v", err)
	}
	if ws2.count() != 1 || ws2.calls[0].userID != "u-2" {
		t.Fatalf("ws2 calls = %+v", ws2.calls)
	}

	n.RebindWithWS(nil, nil, nil, nil)
	if err := n.Send(ctx, &testNotification{channels: []string{"ws"}, wsUser: "u-3"}); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("nil WSSender error = %v, want not configured", err)
	}
	// Public constructor compatibility: concrete *websocket.Manager and nil both work.
	if n2 := New(nil, nil, nil, nil); n2 == nil {
		t.Fatal("New returned nil")
	}
}
