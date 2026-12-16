package mail

import (
	"context"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/logger"
)

// logDriver registers the local-development log mailer.
type logDriver struct{}

func (logDriver) Name() string { return "log" }

func (logDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	from := ""
	if cfg != nil {
		from = cfg.From
	}
	return &logSender{from: from}, nil
}

// logSender logs the message to the unified logger instead of sending it. It
// is for local development only; CheckProduction rejects it in production.
type logSender struct {
	from string
}

func (s *logSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	fields := []zap.Field{
		zap.String("from", firstNonEmpty(msg.From, s.from)),
		zap.Strings("to", msg.To),
		zap.Strings("cc", msg.Cc),
		zap.Strings("bcc", msg.Bcc),
		zap.String("subject", msg.Subject),
		zap.String("text", msg.Text),
		zap.String("html", msg.HTML),
		zap.String("reply_to", msg.ReplyTo),
	}
	if len(msg.Headers) > 0 {
		fields = append(fields, zap.Any("headers", msg.Headers))
	}
	if len(msg.Attachments) > 0 {
		names := make([]string, len(msg.Attachments))
		for i, a := range msg.Attachments {
			names[i] = a.Filename
		}
		fields = append(fields, zap.Strings("attachments", names))
	}
	logger.WithContext(ctx).Info("mail: log sender", fields...)
	return nil
}
