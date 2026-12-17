// Package drivers contains optional cloud mail drivers (Aliyun, Tencent,
// SendCloud). Driver files are isolated by fine-grained build tags and depend
// only on mail/driver, mail/internal/mailutil and config; they never import
// public mail.
package drivers

import (
	"github.com/yekern/axon/mail/driver"
	"github.com/yekern/axon/mail/internal/mailutil"
)

type (
	Mailer     = driver.Mailer
	Message    = driver.Message
	Attachment = driver.Attachment
)

func validateMessage(msg Message) error { return mailutil.ValidateMessage(msg) }

func firstNonEmpty(values ...string) string { return mailutil.FirstNonEmpty(values...) }

func headersJSON(headers map[string]string) (string, error) { return mailutil.HeadersJSON(headers) }

func splitAddress(s string) (name, addr string, err error) { return mailutil.SplitAddress(s) }

func optString(s string) *string { return mailutil.OptString(s) }
