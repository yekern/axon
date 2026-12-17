package mail

import "github.com/yekern/axon/mail/internal/mailutil"

func validateMessage(msg Message) error { return mailutil.ValidateMessage(msg) }

func firstNonEmpty(values ...string) string { return mailutil.FirstNonEmpty(values...) }

func headersJSON(headers map[string]string) (string, error) { return mailutil.HeadersJSON(headers) }

func splitAddress(s string) (name, addr string, err error) { return mailutil.SplitAddress(s) }

func optString(s string) *string { return mailutil.OptString(s) }
