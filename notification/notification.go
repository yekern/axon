// Package notification provides multi-channel notification orchestration over
// the framework mail/sms/websocket abilities with per-channel failure isolation
// and queue-backed asynchronous delivery - notification.md.
package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/logger"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/queue"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/websocket"
)

// Queue topic and consumer group for SendAsync/Consume.
const (
	Topic         = "notifications"
	ConsumerGroup = "notifications"

	dedupCleanupTimeout = 2 * time.Second
)

// Notification declares the channels a notification targets and supplies the
// per-channel payloads. Accessors are only called for requested channels.
type Notification interface {
	Channels() []string               // "mail" | "sms" | "ws"
	Mail() *mail.Message              // called when Channels includes "mail"
	Sms() *sms.SendRequest            // called when Channels includes "sms"
	Ws() (userID string, payload any) // called when Channels includes "ws"
}

// WSSender is the minimal user-targeted websocket surface the notifier needs.
// *websocket.Manager implements it; applications/tests may inject any adapter
// without depending on the concrete websocket manager.
type WSSender interface {
	SendToUser(userID string, data []byte)
}

// Notifier dispatches notifications over mail/sms/websocket and publishes
// async notifications to the queue.
type Notifier struct {
	mailer mail.Mailer
	sms    sms.Sender
	ws     WSSender
	queue  queue.Queue

	dedup           cache.CacheInterface
	dedupTTL        time.Duration
	dedupConfigured bool

	headerMu sync.Mutex // serializes msg.Headers updates for concurrent Handle calls
}

// defaultDedupTTL bounds how long per-channel delivery markers are kept when
// async notifications are delivered through drivers that do not preserve
// updated message headers on broker redelivery (NSQ/RocketMQ).
const defaultDedupTTL = 24 * time.Hour

// New wires the notifier with the framework abilities. Any dependency may be
// nil; requesting its channel then fails that channel only.
func New(mailer mail.Mailer, smsSender sms.Sender, ws *websocket.Manager, q queue.Queue) *Notifier {
	var sender WSSender
	if ws != nil {
		sender = ws
	}
	return NewWithWS(mailer, smsSender, sender, q)
}

// NewWithWS is the interface-based constructor. It accepts any WSSender
// (including *websocket.Manager) and keeps nil dependencies safe per channel.
func NewWithWS(mailer mail.Mailer, smsSender sms.Sender, ws WSSender, q queue.Queue) *Notifier {
	return &Notifier{mailer: mailer, sms: smsSender, ws: ws, queue: q}
}

// SetDedupStore enables cache-backed per-channel delivery dedup for async
// notifications. Drivers that do not persist updated msg.Headers on broker
// redelivery (NSQ/RocketMQ) then still skip channels already delivered on an
// earlier attempt. When the store implements cache.AtomicLockStore, Handle
// atomically claims each (notification, channel) before sending; legacy stores
// fall back to best-effort read-then-write markers. ttl <= 0 uses 24h. Call
// during bootstrap before serving.
func (n *Notifier) SetDedupStore(store cache.CacheInterface, ttl time.Duration) {
	if n == nil {
		return
	}
	if ttl <= 0 {
		ttl = defaultDedupTTL
	}
	n.dedup = store
	n.dedupTTL = ttl
	n.dedupConfigured = true
}

// SetDefaultDedupStore applies the framework's default cache-backed dedup
// store only when SetDedupStore was not called explicitly. Bootstrap and
// Application.SetCache use it so a Provider's explicit dedup choice (including
// SetDedupStore(nil, 0) to disable dedup) is never overwritten.
func (n *Notifier) SetDefaultDedupStore(store cache.CacheInterface, ttl time.Duration) {
	if n == nil || n.dedupConfigured {
		return
	}
	if ttl <= 0 {
		ttl = defaultDedupTTL
	}
	n.dedup = store
	n.dedupTTL = ttl
}

// DedupConfigured reports whether SetDedupStore was called explicitly (used by
// bootstrap to avoid overwriting provider configuration with defaults).
func (n *Notifier) DedupConfigured() bool {
	return n != nil && n.dedupConfigured
}

// Rebind replaces the dependencies with the application's final instances.
// Bootstrap calls it after business providers ran so provider overrides
// (SetMailer/SetSMS/SetWebSocket/SetQueue) are honored by the default notifier.
func (n *Notifier) Rebind(mailer mail.Mailer, smsSender sms.Sender, ws *websocket.Manager, q queue.Queue) {
	var sender WSSender
	if ws != nil {
		sender = ws
	}
	n.RebindWithWS(mailer, smsSender, sender, q)
}

// RebindWithWS is the interface-based form of Rebind. Passing a nil sender
// disables the ws channel without affecting mail/sms/queue.
func (n *Notifier) RebindWithWS(mailer mail.Mailer, smsSender sms.Sender, ws WSSender, q queue.Queue) {
	if n == nil {
		return
	}
	n.mailer = mailer
	n.sms = smsSender
	n.ws = ws
	n.queue = q
}

// Send delivers ntf to every requested channel. A failing channel is logged
// and does not stop the remaining channels; all channel errors are aggregated
// and returned.
func (n *Notifier) Send(ctx context.Context, ntf Notification) error {
	if n == nil {
		return errors.New("notification: nil notifier")
	}
	if ntf == nil {
		return errors.New("notification: nil notification")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	for _, raw := range uniqueChannels(ntf.Channels()) {
		if err := n.sendOne(ctx, raw, ntf); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (n *Notifier) sendOne(ctx context.Context, raw string, ntf Notification) error {
	var err error
	switch normalizeChannel(raw) {
	case "mail":
		err = n.sendMail(ctx, ntf)
	case "sms":
		err = n.sendSMS(ctx, ntf)
	case "ws":
		err = n.sendWS(ctx, ntf)
	default:
		err = fmt.Errorf("unsupported channel %q", raw)
	}
	if err == nil {
		return nil
	}
	err = fmt.Errorf("notification: channel %q: %w", raw, err)
	logger.WithContext(ctx).Error("notification: channel failed",
		zap.String("channel", raw), zap.Error(err))
	return err
}

func normalizeChannel(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// uniqueChannels deduplicates channels case-insensitively while preserving the
// first occurrence order (e.g. "mail" and " MAIL " dispatch once).
func uniqueChannels(channels []string) []string {
	seen := make(map[string]struct{}, len(channels))
	out := make([]string, 0, len(channels))
	for _, raw := range channels {
		key := normalizeChannel(raw)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, raw)
	}
	return out
}

func (n *Notifier) sendMail(ctx context.Context, ntf Notification) error {
	if n.mailer == nil {
		return errors.New("mail not configured")
	}
	msg := ntf.Mail()
	if msg == nil {
		return errors.New("mail payload is nil")
	}
	return n.mailer.Send(ctx, *msg)
}

func (n *Notifier) sendSMS(ctx context.Context, ntf Notification) error {
	if n.sms == nil {
		return errors.New("sms not configured")
	}
	req := ntf.Sms()
	if req == nil {
		return errors.New("sms payload is nil")
	}
	res, err := n.sms.Send(ctx, *req)
	if err != nil {
		return err
	}
	if res != nil && res.Fail > 0 {
		// A custom/legacy Sender may return a result with failures and a nil
		// error; never mark the SMS channel delivered unless every recipient
		// succeeded.
		if res.Success > 0 {
			return &sms.PartialError{Result: res}
		}
		return &sms.AllFailedError{Result: res}
	}
	return nil
}

func (n *Notifier) sendWS(ctx context.Context, ntf Notification) error {
	if n.ws == nil {
		return errors.New("websocket not configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	userID, payload := ntf.Ws()
	if userID == "" {
		return errors.New("ws user id is empty")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal ws payload: %w", err)
	}
	n.ws.SendToUser(userID, data)
	return nil
}

// queuedNotification is the serialized wire form stored by SendAsync and
// decoded by Handle.
type queuedNotification struct {
	ID          string           `json:"id,omitempty"`
	ChannelList []string         `json:"channels"`
	MailMsg     *mail.Message    `json:"mail,omitempty"`
	SmsReq      *sms.SendRequest `json:"sms,omitempty"`
	WsUser      string           `json:"ws_user,omitempty"`
	WsPayload   json.RawMessage  `json:"ws_payload,omitempty"`
}

func (q *queuedNotification) Channels() []string { return q.ChannelList }

func (q *queuedNotification) Mail() *mail.Message { return q.MailMsg }

func (q *queuedNotification) Sms() *sms.SendRequest { return q.SmsReq }

func (q *queuedNotification) Ws() (string, any) { return q.WsUser, q.WsPayload }

// SendAsync serializes ntf and publishes it to the notification queue topic.
// Only accessors for the requested channels are evaluated, so unserializable
// payloads fail fast before publishing.
func (n *Notifier) SendAsync(ctx context.Context, ntf Notification) error {
	if n == nil {
		return errors.New("notification: nil notifier")
	}
	if ntf == nil {
		return errors.New("notification: nil notification")
	}
	if n.queue == nil {
		return errors.New("notification: queue not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	channels := uniqueChannels(ntf.Channels())
	id := uuid.NewString()
	env := &queuedNotification{ID: id, ChannelList: channels}
	for _, raw := range channels {
		switch normalizeChannel(raw) {
		case "mail":
			env.MailMsg = ntf.Mail()
			if env.MailMsg == nil {
				return fmt.Errorf("notification: channel %q: mail payload is nil", raw)
			}
		case "sms":
			env.SmsReq = ntf.Sms()
			if env.SmsReq == nil {
				return fmt.Errorf("notification: channel %q: sms payload is nil", raw)
			}
		case "ws":
			userID, payload := ntf.Ws()
			if userID == "" {
				return fmt.Errorf("notification: channel %q: ws user id is empty", raw)
			}
			env.WsUser = userID
			if payload != nil {
				data, err := json.Marshal(payload)
				if err != nil {
					return fmt.Errorf("notification: marshal ws payload: %w", err)
				}
				env.WsPayload = data
			}
		default:
			return fmt.Errorf("notification: channel %q: unsupported channel", raw)
		}
	}
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("notification: marshal: %w", err)
	}
	msg := &queue.Message{
		ID:      id,
		Body:    body,
		Headers: map[string]string{"type": "notification"},
	}
	if err := n.queue.Publish(ctx, Topic, msg); err != nil {
		return fmt.Errorf("notification: publish: %w", err)
	}
	return nil
}

// Handle decodes one queued notification message and delivers it (a queue
// Handler). It can be registered manually or used through Consume. Channels
// already delivered on a previous attempt are recorded in msg.Headers
// ("axon:notified") and, when a dedup store is configured, in the cache under
// the notification body ID. The cache marker makes retries safe even for
// drivers that redeliver the original broker message without mutated headers
// (NSQ/RocketMQ): only failed channels are resent.
//
// With an AtomicLockStore dedup cache, each (notification, channel) is claimed
// atomically before sendOne so concurrent Handle calls send at most once. A
// failed send releases the claim (best effort) so the channel can be retried;
// a panicking sender/Notification releases the claim before the panic
// propagates. If the release itself fails, the claim remains until dedupTTL
// expires and retries skip that channel during that window. Cache outages
// degrade to best-effort at-least-once delivery with a warning, never dropping
// the send.
func (n *Notifier) Handle(ctx context.Context, msg *queue.Message) error {
	if n == nil {
		return errors.New("notification: nil notifier")
	}
	if msg == nil {
		return errors.New("notification: nil queue message")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var env queuedNotification
	if err := json.Unmarshal(msg.Body, &env); err != nil {
		return fmt.Errorf("notification: decode queue message: %w", err)
	}
	notified := map[string]bool{}
	n.headerMu.Lock()
	if msg.Headers != nil {
		for _, ch := range strings.Split(msg.Headers[notifiedHeader], ",") {
			if ch = normalizeChannel(ch); ch != "" {
				notified[ch] = true
			}
		}
	}
	n.headerMu.Unlock()
	dedupKey := func(ch string) string { return cache.KeyPrefixNotification + "delivered:" + env.ID + ":" + ch }
	atomicStore, hasAtomic := n.dedup.(cache.AtomicLockStore)
	if n.dedup != nil && env.ID != "" && !hasAtomic {
		for _, raw := range uniqueChannels(env.ChannelList) {
			ch := normalizeChannel(raw)
			if notified[ch] {
				continue
			}
			res := cache.Fetch(ctx, n.dedup, dedupKey(ch))
			switch res.Status {
			case cache.ReadHit:
				notified[ch] = true
			case cache.ReadUnavailable:
				// Dedup is best-effort at-least-once protection; a cache outage
				// must not drop notifications. Log and proceed without the marker.
				logger.WithContext(ctx).Warn("notification: dedup marker read failed",
					zap.String("channel", ch), zap.String("notification_id", env.ID), zap.Error(res.Err))
			case cache.ReadCorrupt:
				logger.WithContext(ctx).Warn("notification: corrupt dedup marker ignored",
					zap.String("channel", ch), zap.String("notification_id", env.ID), zap.Error(res.Err))
			}
		}
	}
	var errs []error
	var done []string
	for _, raw := range uniqueChannels(env.ChannelList) {
		ch := normalizeChannel(raw)
		if notified[ch] {
			continue
		}
		key := ""
		claimToken := ""
		claimed := false
		if n.dedup != nil && env.ID != "" {
			key = dedupKey(ch)
			if hasAtomic {
				token := uuid.NewString()
				ok, err := atomicStore.SetNX(ctx, key, token, n.dedupTTL)
				if err != nil {
					// Cache unavailable: warn and deliver without dedup protection.
					logger.WithContext(ctx).Warn("notification: dedup claim failed; delivering without dedup",
						zap.String("channel", ch), zap.String("notification_id", env.ID), zap.Error(err))
				} else if !ok {
					// Already delivered or currently being delivered concurrently;
					// do not add it to this message's notified header because an
					// in-flight send owned by another Handle may still fail.
					continue
				} else {
					claimed = true
					claimToken = token
				}
			}
		}
		var sendErr error
		if claimed {
			sendErr = n.sendOneClaimed(ctx, atomicStore, key, claimToken, raw, ch, env.ID, &env)
		} else {
			sendErr = n.sendOne(ctx, raw, &env)
		}
		if sendErr != nil {
			errs = append(errs, sendErr)
			continue
		}
		notified[ch] = true
		done = append(done, ch)
		if n.dedup != nil && env.ID != "" && !hasAtomic {
			writeCtx, writeCancel := dedupCleanupContext(ctx)
			err := n.dedup.Set(writeCtx, key, "1", n.dedupTTL)
			writeCancel()
			if err != nil {
				logger.WithContext(ctx).Warn("notification: dedup marker write failed",
					zap.String("channel", ch), zap.String("notification_id", env.ID), zap.Error(err))
			}
		}
	}
	if len(done) > 0 {
		all := make([]string, 0, len(notified))
		for ch := range notified {
			all = append(all, ch)
		}
		n.headerMu.Lock()
		if msg.Headers == nil {
			msg.Headers = map[string]string{}
		}
		// Merge any header written by a concurrent Handle of the same message
		// so neither update is lost.
		for _, ch := range strings.Split(msg.Headers[notifiedHeader], ",") {
			if ch = normalizeChannel(ch); ch != "" {
				if !notified[ch] {
					notified[ch] = true
					all = append(all, ch)
				}
			}
		}
		sort.Strings(all)
		msg.Headers[notifiedHeader] = strings.Join(all, ",")
		n.headerMu.Unlock()
	}
	return errors.Join(errs...)
}

const notifiedHeader = "axon:notified"

// sendOneClaimed sends one channel while holding its atomic dedup claim.
// Normal errors and panics release the claim with an owner-checked delete under
// a detached bounded context; panics are propagated unchanged so the queue
// worker recovery/retry path still sees them.
func (n *Notifier) sendOneClaimed(
	ctx context.Context,
	store cache.AtomicLockStore,
	key, token, raw, channel, notificationID string,
	env *queuedNotification,
) error {
	defer func() {
		if rec := recover(); rec != nil {
			releaseDedupClaim(ctx, store, key, token, channel, notificationID)
			panic(rec)
		}
	}()
	if err := n.sendOne(ctx, raw, env); err != nil {
		releaseDedupClaim(ctx, store, key, token, channel, notificationID)
		return err
	}
	return nil
}

func releaseDedupClaim(ctx context.Context, store cache.AtomicLockStore, key, token, channel, notificationID string) {
	if store == nil || token == "" {
		return
	}
	relCtx, relCancel := dedupCleanupContext(ctx)
	released, err := store.CompareAndDelete(relCtx, key, token)
	relCancel()
	if err != nil {
		logger.WithContext(ctx).Warn("notification: dedup claim release failed; channel skipped until TTL expiry",
			zap.String("channel", channel), zap.String("notification_id", notificationID), zap.Error(err))
	} else if !released {
		logger.WithContext(ctx).Warn("notification: dedup claim release skipped (claim expired or replaced)",
			zap.String("channel", channel), zap.String("notification_id", notificationID))
	}
}

// dedupCleanupContext detaches cleanup/marker writes from caller cancellation
// while still bounding the backend operation.
func dedupCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(ctx), dedupCleanupTimeout)
}

// Consume runs the notification queue consumer (topic notifications, group
// notifications) until ctx is canceled.
func (n *Notifier) Consume(ctx context.Context, opts ...queue.ConsumeOption) error {
	if n == nil || n.queue == nil {
		return errors.New("notification: queue not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return n.queue.Consume(ctx, Topic, ConsumerGroup, n.Handle, opts...)
}
