// Package mailutil holds mail message validation/encoding helpers shared by
// core drivers and optional cloud drivers. It must not import public mail.
package mailutil

import (
	"encoding/json"
	"errors"
	"fmt"
	stdmail "net/mail"
	"regexp"
	"strings"

	"github.com/yekern/axon/mail/driver"
)

var headerNameRe = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]+$")

// ValidateMessage checks driver-agnostic requirements and rejects header
// injection in addresses, subjects, filenames and custom headers.
func ValidateMessage(msg driver.Message) error {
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

// FirstNonEmpty returns the first non-empty value.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// HeadersJSON encodes custom headers for vendor APIs.
func HeadersJSON(headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "", nil
	}
	b, err := json.Marshal(headers)
	if err != nil {
		return "", fmt.Errorf("mail: encode headers: %w", err)
	}
	return string(b), nil
}

// SplitAddress parses "addr" or "Name <addr>".
func SplitAddress(s string) (name, addr string, err error) {
	a, err := stdmail.ParseAddress(strings.TrimSpace(s))
	if err != nil {
		return "", "", err
	}
	return a.Name, a.Address, nil
}

// OptString returns a pointer to s, or nil when empty.
func OptString(s string) *string {
	if s == "" {
		return nil
	}
	return new(s)
}
