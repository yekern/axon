// Package driver is the leaf contract for mail drivers: Mailer/Message/
// Attachment/Driver. It must not import the public mail facade.
package driver

import (
	"context"

	"github.com/yekern/axon/config"
)

// Mailer sends one email message synchronously.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// Message is the driver-agnostic email input.
type Message struct {
	From        string
	To          []string
	Cc          []string
	Bcc         []string
	Subject     string
	Text        string
	HTML        string
	Attachments []Attachment
	ReplyTo     string
	Headers     map[string]string
}

// Attachment is one file attached to a message.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
	Inline      bool
}

// Driver constructs a Mailer from the mail config.
type Driver interface {
	Name() string
	Open(cfg *config.MailConfig) (Mailer, error)
}
