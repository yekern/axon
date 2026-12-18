package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
	axonlogger "github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/sms"
)

type blockingMailer struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	calls   atomic.Int32
}

func newBlockingMailer() *blockingMailer {
	return &blockingMailer{started: make(chan struct{}), release: make(chan struct{})}
}

func (m *blockingMailer) Send(ctx context.Context, _ mail.Message) error {
	m.calls.Add(1)
	m.once.Do(func() { close(m.started) })
	select {
	case <-m.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type controlledAtomicCache struct {
	cache.CacheInterface
	atomic           cache.AtomicLockStore
	setNXErr         error
	compareDeleteErr error
}

func (c *controlledAtomicCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if c.setNXErr != nil {
		return false, c.setNXErr
	}
	return c.atomic.SetNX(ctx, key, value, ttl)
}

func (c *controlledAtomicCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if c.compareDeleteErr != nil {
		return false, c.compareDeleteErr
	}
	return c.atomic.CompareAndDelete(ctx, key, value)
}

func (c *controlledAtomicCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	return c.atomic.CompareAndRenew(ctx, key, value, ttl)
}

type controlledLegacyCache struct {
	cache.CacheInterface
	getErr error
	setErr error
}

func (c *controlledLegacyCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if c.setErr != nil {
		return c.setErr
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func (c *controlledLegacyCache) GetWithError(ctx context.Context, key string) (any, bool, error) {
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	v, ok := c.CacheInterface.Get(ctx, key)
	return v, ok, nil
}

func (c *controlledLegacyCache) GetAndDeleteWithError(ctx context.Context, key string) (any, bool, error) {
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	v, ok := c.CacheInterface.GetAndDelete(ctx, key)
	return v, ok, nil
}

func (c *controlledLegacyCache) HasWithError(ctx context.Context, key string) (bool, error) {
	if c.getErr != nil {
		return false, c.getErr
	}
	return c.CacheInterface.Has(ctx, key), nil
}

type hookMailer struct {
	onSend func()
	err    func() error
	calls  atomic.Int32
}

func (m *hookMailer) Send(context.Context, mail.Message) error {
	m.calls.Add(1)
	if m.onSend != nil {
		m.onSend()
	}
	if m.err != nil {
		return m.err()
	}
	return nil
}

type ctxSensitiveAtomicCache struct {
	cache.CacheInterface
	atomic cache.AtomicLockStore
}

func (c *ctxSensitiveAtomicCache) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return c.atomic.SetNX(ctx, key, value, ttl)
}

func (c *ctxSensitiveAtomicCache) CompareAndDelete(ctx context.Context, key, value string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return c.atomic.CompareAndDelete(ctx, key, value)
}

func (c *ctxSensitiveAtomicCache) CompareAndRenew(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return c.atomic.CompareAndRenew(ctx, key, value, ttl)
}

type ctxSensitiveLegacyCache struct {
	cache.CacheInterface
}

func (c *ctxSensitiveLegacyCache) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.CacheInterface.Set(ctx, key, value, ttl)
}

func newDedupMemory(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	return c
}

func observedDedupContext() (context.Context, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.WarnLevel)
	return axonlogger.WithLogger(context.Background(), zap.New(core)), logs
}

func mailQueueMessage(t *testing.T, id string) *queue.Message {
	t.Helper()
	body, err := json.Marshal(&queuedNotification{
		ID:          id,
		ChannelList: []string{"mail"},
		MailMsg:     &mail.Message{To: []string{"a@example.com"}, Subject: "S", Text: "T"},
	})
	if err != nil {
		t.Fatalf("marshal notification: %v", err)
	}
	return &queue.Message{ID: id, Body: body, Headers: map[string]string{"type": "notification"}}
}

func dedupKeyFor(id, channel string) string {
	return cache.KeyPrefixNotification + "delivered:" + id + ":" + channel
}

func TestHandleConcurrentDedupClaimSendsOnce(t *testing.T) {
	ctx := context.Background()
	dedup := newDedupMemory(t)
	bm := newBlockingMailer()
	n := &Notifier{mailer: bm}
	n.SetDedupStore(dedup, time.Hour)
	msg := mailQueueMessage(t, "concurrent-1")

	firstErr := make(chan error, 1)
	go func() { firstErr <- n.Handle(ctx, msg) }()
	select {
	case <-bm.started:
	case <-time.After(2 * time.Second):
		t.Fatal("first Handle did not reach the mailer")
	}

	secondErr := make(chan error, 1)
	go func() { secondErr <- n.Handle(ctx, msg) }()
	select {
	case err := <-secondErr:
		if err != nil {
			t.Fatalf("second Handle: %v", err)
		}
	case <-time.After(time.Second):
		close(bm.release)
		<-firstErr
		t.Fatal("second Handle blocked instead of skipping the claimed channel")
	}
	close(bm.release)
	if err := <-firstErr; err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	if got := bm.calls.Load(); got != 1 {
		t.Fatalf("mailer calls = %d, want 1 despite concurrent Handle", got)
	}
	if !dedup.Has(ctx, dedupKeyFor("concurrent-1", "mail")) {
		t.Fatal("successful channel missing dedup marker")
	}
}

func TestHandleFailedChannelReleasesClaimForRetry(t *testing.T) {
	ctx := context.Background()
	dedup := newDedupMemory(t)
	ml := &stubMailer{err: errors.New("mail down")}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(dedup, time.Hour)
	msg := mailQueueMessage(t, "retry-1")
	key := dedupKeyFor("retry-1", "mail")

	if err := n.Handle(ctx, msg); err == nil {
		t.Fatal("first Handle should return the mail error")
	}
	if dedup.Has(ctx, key) {
		t.Fatal("failed send left a claim/delivered marker")
	}
	ml.mu.Lock()
	ml.err = nil
	ml.mu.Unlock()
	if err := n.Handle(ctx, msg); err != nil {
		t.Fatalf("retry Handle: %v", err)
	}
	if ml.count() != 2 {
		t.Fatalf("mailer calls after retry = %d, want 2", ml.count())
	}
	if !dedup.Has(ctx, key) {
		t.Fatal("successful retry did not keep the delivered claim")
	}
	if err := n.Handle(ctx, &queue.Message{ID: msg.ID, Body: msg.Body}); err != nil {
		t.Fatalf("redelivery Handle: %v", err)
	}
	if ml.count() != 2 {
		t.Fatalf("delivered channel resent: calls=%d", ml.count())
	}
}

func TestHandleClaimReleaseFailureSkipsRetryWindow(t *testing.T) {
	dedup := newDedupMemory(t)
	controlled := &controlledAtomicCache{
		CacheInterface:   dedup,
		atomic:           dedup.(cache.AtomicLockStore),
		compareDeleteErr: errors.New("cache release down"),
	}
	ml := &stubMailer{err: errors.New("mail down")}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(controlled, time.Hour)
	ctx, logs := observedDedupContext()
	msg := mailQueueMessage(t, "release-fail-1")
	key := dedupKeyFor("release-fail-1", "mail")

	if err := n.Handle(ctx, msg); err == nil {
		t.Fatal("first Handle should return the mail error")
	}
	if !dedup.Has(ctx, key) {
		t.Fatal("failed claim release should leave the claim until TTL")
	}
	if logs.FilterMessage("notification: dedup claim release failed; channel skipped until TTL expiry").Len() == 0 {
		t.Fatal("missing claim release failure warning")
	}
	ml.mu.Lock()
	ml.err = nil
	ml.mu.Unlock()
	if err := n.Handle(ctx, msg); err != nil {
		t.Fatalf("retry Handle: %v", err)
	}
	if ml.count() != 1 {
		t.Fatalf("channel retried despite unreleased claim: calls=%d", ml.count())
	}
}

func TestHandleDedupCacheOutageBestEffort(t *testing.T) {
	// Atomic claim backend unavailable: send anyway and warn.
	dedup := newDedupMemory(t)
	atomicDown := &controlledAtomicCache{
		CacheInterface: dedup,
		atomic:         dedup.(cache.AtomicLockStore),
		setNXErr:       errors.New("cache down"),
	}
	ml := &stubMailer{}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(atomicDown, time.Hour)
	ctx, logs := observedDedupContext()
	if err := n.Handle(ctx, mailQueueMessage(t, "outage-atomic-1")); err != nil {
		t.Fatalf("Handle with unavailable claim cache: %v", err)
	}
	if ml.count() != 1 {
		t.Fatalf("notification dropped during claim outage: calls=%d", ml.count())
	}
	if logs.FilterMessage("notification: dedup claim failed; delivering without dedup").Len() == 0 {
		t.Fatal("missing dedup claim outage warning")
	}

	// Legacy fallback read/write outage: still send and log both warnings.
	legacyBase := newDedupMemory(t)
	legacyDown := &controlledLegacyCache{
		CacheInterface: legacyBase,
		getErr:         errors.New("cache read down"),
		setErr:         errors.New("cache write down"),
	}
	ml2 := &stubMailer{}
	n2 := &Notifier{mailer: ml2}
	n2.SetDedupStore(legacyDown, time.Hour)
	ctx2, logs2 := observedDedupContext()
	if err := n2.Handle(ctx2, mailQueueMessage(t, "outage-legacy-1")); err != nil {
		t.Fatalf("Handle with legacy cache outage: %v", err)
	}
	if ml2.count() != 1 {
		t.Fatalf("notification dropped during legacy cache outage: calls=%d", ml2.count())
	}
	if logs2.FilterMessage("notification: dedup marker read failed").Len() == 0 {
		t.Fatal("missing dedup read outage warning")
	}
	if logs2.FilterMessage("notification: dedup marker write failed").Len() == 0 {
		t.Fatal("missing dedup marker write failure warning")
	}
}

func TestHandleFailedChannelReleasesClaimWithCanceledContext(t *testing.T) {
	base := newDedupMemory(t)
	store := &ctxSensitiveAtomicCache{CacheInterface: base, atomic: base.(cache.AtomicLockStore)}
	var fail atomic.Bool
	fail.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ml := &hookMailer{
		onSend: func() {
			if fail.Load() {
				cancel()
			}
		},
		err: func() error {
			if fail.Load() {
				return errors.New("mail down")
			}
			return nil
		},
	}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(store, time.Hour)
	msg := mailQueueMessage(t, "cancel-claim")
	if err := n.Handle(ctx, msg); err == nil {
		t.Fatal("expected first send failure")
	}
	key := dedupKeyFor("cancel-claim", "mail")
	if base.Has(context.Background(), key) {
		t.Fatal("claim marker leaked after canceled send failure")
	}
	fail.Store(false)
	if err := n.Handle(context.Background(), &queue.Message{ID: msg.ID, Body: msg.Body}); err != nil {
		t.Fatalf("retry Handle: %v", err)
	}
	if got := ml.calls.Load(); got != 2 {
		t.Fatalf("sender calls = %d, want 2 (failed channel retryable)", got)
	}
	if !base.Has(context.Background(), key) {
		t.Fatal("delivered marker missing after successful retry")
	}
}

func TestHandleLegacyMarkerWriteUsesDetachedContext(t *testing.T) {
	base := newDedupMemory(t)
	store := &ctxSensitiveLegacyCache{CacheInterface: base}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ml := &hookMailer{onSend: cancel}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(store, time.Hour)
	msg := mailQueueMessage(t, "cancel-legacy")
	if err := n.Handle(ctx, msg); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	key := dedupKeyFor("cancel-legacy", "mail")
	if !base.Has(context.Background(), key) {
		t.Fatal("legacy delivered marker missing after canceled context")
	}
	if err := n.Handle(context.Background(), &queue.Message{ID: msg.ID, Body: msg.Body}); err != nil {
		t.Fatalf("redelivery Handle: %v", err)
	}
	if got := ml.calls.Load(); got != 1 {
		t.Fatalf("sender calls = %d, want 1", got)
	}
}

func TestHandleLegacyCacheFallbackSkipsDeliveredChannel(t *testing.T) {
	base := newDedupMemory(t)
	legacy := &controlledLegacyCache{CacheInterface: base}
	ml := &stubMailer{}
	n := &Notifier{mailer: ml}
	n.SetDedupStore(legacy, time.Hour)
	ctx := context.Background()
	msg := mailQueueMessage(t, "legacy-1")
	if err := n.Handle(ctx, msg); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	// Fresh message without updated headers still skips via the fallback marker.
	if err := n.Handle(ctx, &queue.Message{ID: msg.ID, Body: msg.Body}); err != nil {
		t.Fatalf("redelivery Handle: %v", err)
	}
	if ml.count() != 1 {
		t.Fatalf("legacy fallback resent delivered channel: calls=%d", ml.count())
	}
	if !base.Has(ctx, dedupKeyFor("legacy-1", "mail")) {
		t.Fatal("legacy fallback did not write dedup marker")
	}
}
