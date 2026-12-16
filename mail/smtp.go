package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	gomail "github.com/wneessen/go-mail"

	"github.com/yekern/axon/config"
)

// smtpTransport is the narrow go-mail client surface the smtp sender uses;
// *gomail.Client satisfies it and tests inject a fake.
type smtpTransport interface {
	DialAndSendWithContext(ctx context.Context, msgs ...*gomail.Msg) error
}

type smtpSender struct {
	transport smtpTransport
	from      string
}

// smtpDriver registers the SMTP mailer (go-mail, implicit SSL or STARTTLS).
type smtpDriver struct{}

func (smtpDriver) Name() string { return "smtp" }

func (smtpDriver) Open(cfg *config.MailConfig) (Mailer, error) {
	if cfg == nil || cfg.SMTP.Host == "" {
		return nil, errors.New("mail: smtp host is required")
	}
	port := cfg.SMTP.Port
	if port <= 0 {
		if cfg.SMTP.SSL {
			port = 465
		} else {
			port = 587
		}
	}
	opts := []gomail.Option{
		gomail.WithPort(port),
		gomail.WithTimeout(30 * time.Second),
	}
	if cfg.SMTP.SSL {
		// Implicit TLS (typically port 465).
		opts = append(opts, gomail.WithSSL())
	} else {
		// STARTTLS (typically port 587), required.
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	}
	if cfg.SMTP.Username != "" {
		opts = append(opts,
			gomail.WithUsername(cfg.SMTP.Username),
			gomail.WithPassword(cfg.SMTP.Password),
			gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
		)
	}
	client, err := gomail.NewClient(cfg.SMTP.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("mail: smtp client: %w", err)
	}
	return &smtpSender{
		transport: client,
		from:      firstNonEmpty(cfg.From, cfg.SMTP.Username),
	}, nil
}

func (s *smtpSender) Send(ctx context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}
	from := firstNonEmpty(msg.From, s.from)
	if from == "" {
		return errors.New("mail: from address is required")
	}
	m, err := buildSMTPMessage(from, msg)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.transport.DialAndSendWithContext(ctx, m)
}

// buildSMTPMessage maps Message onto a go-mail Msg: text/HTML bodies (both =
// multipart/alternative), recipients, Reply-To, custom headers and
// attachments; Inline attachments are embedded with their filename as cid.
func buildSMTPMessage(from string, msg Message) (*gomail.Msg, error) {
	m := gomail.NewMsg()
	if err := m.From(from); err != nil {
		return nil, fmt.Errorf("mail: invalid from %q: %w", from, err)
	}
	if len(msg.To) > 0 {
		if err := m.SetAddrHeader(gomail.HeaderTo, msg.To...); err != nil {
			return nil, fmt.Errorf("mail: invalid to: %w", err)
		}
	}
	if len(msg.Cc) > 0 {
		if err := m.SetAddrHeader(gomail.HeaderCc, msg.Cc...); err != nil {
			return nil, fmt.Errorf("mail: invalid cc: %w", err)
		}
	}
	if len(msg.Bcc) > 0 {
		if err := m.SetAddrHeader(gomail.HeaderBcc, msg.Bcc...); err != nil {
			return nil, fmt.Errorf("mail: invalid bcc: %w", err)
		}
	}
	if msg.ReplyTo != "" {
		if err := m.SetAddrHeader(gomail.HeaderReplyTo, msg.ReplyTo); err != nil {
			return nil, fmt.Errorf("mail: invalid reply-to: %w", err)
		}
	}
	m.Subject(msg.Subject)
	switch {
	case msg.Text != "" && msg.HTML != "":
		m.SetBodyString(gomail.TypeTextPlain, msg.Text)
		m.AddAlternativeString(gomail.TypeTextHTML, msg.HTML)
	case msg.HTML != "":
		m.SetBodyString(gomail.TypeTextHTML, msg.HTML)
	default:
		m.SetBodyString(gomail.TypeTextPlain, msg.Text)
	}
	for _, a := range msg.Attachments {
		opts := []gomail.FileOption{gomail.WithFileName(a.Filename)}
		if a.ContentType != "" {
			opts = append(opts, gomail.WithFileContentType(gomail.ContentType(a.ContentType)))
		}
		r := bytes.NewReader(a.Data)
		if a.Inline {
			if err := m.EmbedReader(a.Filename, r, opts...); err != nil {
				return nil, fmt.Errorf("mail: embed %q: %w", a.Filename, err)
			}
			continue
		}
		if err := m.AttachReader(a.Filename, r, opts...); err != nil {
			return nil, fmt.Errorf("mail: attach %q: %w", a.Filename, err)
		}
	}
	for k, v := range msg.Headers {
		m.SetGenHeader(gomail.Header(k), v)
	}
	return m, nil
}
