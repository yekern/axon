// Package mail provides a unified Mailer interface with pluggable drivers:
// smtp via go-mail, vendor APIs (aliyun/tencent/sendcloud added in T23) and log
// for local development — mail.md.
package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdmail "net/mail"
	"regexp"
	"strings"

	"github.com/yekern/axon/config"
)

var headerNameRe = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// Mailer sends one email message synchronously. Batch/marketing sending is
// meant to go through the queue; the interface itself does not embed a queue.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// Message is the driver-agnostic email input. From falls back to the driver's
// default; at least one recipient and one of Text/HTML are required.
type Message struct {
	From        string // sender (defaults to driver/config From)
	To          []string
	Cc          []string
	Bcc         []string
	Subject     string
	Text        string // plain-text body
	HTML        string // HTML body (Text or HTML, at least one)
	Attachments []Attachment
	ReplyTo     string
	Headers     map[string]string
}

// Attachment is one file attached to a message; Inline marks a cid-embedded
// resource for SMTP (its filename is used as the Content-ID).
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
	Inline      bool
}

// Driver constructs a Mailer from the mail config. Name returns the value
// matched against [mail] driver; built-ins come from defaultDrivers and custom
// drivers are injected via bootstrap.Options.MailDrivers — interface injection,
// no global registry.
type Driver interface {
	Name() string
	Open(cfg *config.MailConfig) (Mailer, error)
}

func defaultDrivers() []Driver {
	return []Driver{smtpDriver{}, aliyunDriver{}, tencentDriver{}, sendcloudDriver{}, logDriver{}}
}

func mergeDrivers(builtin, custom []Driver) []Driver {
	if len(custom) == 0 {
		return builtin
	}
	byName := make(map[string]Driver, len(builtin)+len(custom))
	for _, d := range builtin {
		byName[canonicalDriverName(d.Name())] = d
	}
	for _, d := range custom {
		byName[canonicalDriverName(d.Name())] = d
	}
	out := make([]Driver, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	return out
}

// New builds the mailer for the configured driver. Extra drivers extend or
// override the built-ins.
func New(cfg *config.MailConfig, drivers ...Driver) (Mailer, error) {
	if cfg == nil {
		return nil, errors.New("mail: config is required")
	}
	name := normalizeDriver(cfg.Driver)
	for _, d := range mergeDrivers(defaultDrivers(), drivers) {
		if canonicalDriverName(d.Name()) == name {
			return d.Open(cfg)
		}
	}
	return nil, fmt.Errorf("mail: unsupported driver %q", cfg.Driver)
}

// CheckProduction rejects the log driver in production so a misconfigured
// deployment never silently drops outgoing mail.
func CheckProduction(cfg *config.MailConfig, env string) error {
	if cfg == nil || env != "production" {
		return nil
	}
	if normalizeDriver(cfg.Driver) == "log" {
		return errors.New("mail: driver \"log\" is not allowed in production")
	}
	return nil
}

func normalizeDriver(s string) string {
	s = canonicalDriverName(s)
	if s == "" {
		return "log"
	}
	return s
}

// canonicalDriverName lowercases and trims a driver name for matching, so
// custom drivers work regardless of Name() casing.
func canonicalDriverName(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// validateMessage checks the driver-agnostic requirements: at least one
// recipient and a text or HTML body, and rejects CR/LF in address, subject,
// attachment filename, and custom header fields so SMTP/vendor paths cannot
// be used for header injection.
func validateMessage(msg Message) error {
	if len(msg.To) == 0 && len(msg.Cc) == 0 && len(msg.Bcc) == 0 {
		return errors.New("mail: at least one recipient is required")
	}
	if msg.Text == "" && msg.HTML == "" {
		return errors.New("mail: text or html body is required")
	}
	fields := make([]string, 0, 4+len(msg.To)+len(msg.Cc)+len(msg.Bcc))
	fields = append(fields, msg.From, msg.Subject, msg.ReplyTo)
	fields = append(fields, msg.To...)
	fields = append(fields, msg.Cc...)
	fields = append(fields, msg.Bcc...)
	for _, v := range fields {
		if strings.ContainsAny(v, "\r\n") {
			return errors.New("mail: header field contains CR/LF")
		}
	}
	for k, v := range msg.Headers {
		if !headerNameRe.MatchString(k) {
			return fmt.Errorf("mail: invalid header name %q", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("mail: header %q contains CR/LF", k)
		}
	}
	for _, a := range msg.Attachments {
		if strings.ContainsAny(a.Filename, "\r\n") {
			return errors.New("mail: attachment filename contains CR/LF")
		}
		if strings.ContainsAny(a.ContentType, "\r\n") {
			return errors.New("mail: attachment content type contains CR/LF")
		}
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// headersJSON encodes custom headers for vendor APIs that take a JSON header
// object (aliyun/dm, tencent/ses, sendcloud). It returns "" when there are no
// headers.
func headersJSON(headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "", nil
	}
	b, err := json.Marshal(headers)
	if err != nil {
		return "", fmt.Errorf("mail: encode headers: %w", err)
	}
	return string(b), nil
}

// splitAddress parses "addr" or "Name <addr>" into its display name and
// address parts.
func splitAddress(s string) (name, addr string, err error) {
	a, err := stdmail.ParseAddress(strings.TrimSpace(s))
	if err != nil {
		return "", "", err
	}
	return a.Name, a.Address, nil
}

// optString returns a pointer to s, or nil when s is empty.
func optString(s string) *string {
	if s == "" {
		return nil
	}
	return new(s)
}
