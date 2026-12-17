package mail

import "testing"

func TestValidateMessageRejectsHeaderInjection(t *testing.T) {
	base := func() Message {
		return Message{To: []string{"a@example.com"}, Subject: "Hi", Text: "body"}
	}
	bad := []Message{
		func() Message { m := base(); m.Subject = "Hi\r\nBcc: evil@example.com"; return m }(),
		func() Message { m := base(); m.From = "a@example.com\nX: y"; return m }(),
		func() Message {
			m := base()
			m.Headers = map[string]string{"X-Test": "ok\r\nBcc: evil@example.com"}
			return m
		}(),
		func() Message { m := base(); m.Headers = map[string]string{"Bad Header": "x"}; return m }(),
		func() Message { m := base(); m.Attachments = []Attachment{{Filename: "a\nb.txt"}}; return m }(),
	}
	for i, m := range bad {
		if err := validateMessage(m); err == nil {
			t.Fatalf("case %d: message with CR/LF or invalid header accepted", i)
		}
	}
	valid := base()
	valid.Headers = map[string]string{"X-Trace": "trace-1"}
	valid.Attachments = []Attachment{{Filename: "invoice.pdf"}}
	if err := validateMessage(valid); err != nil {
		t.Fatalf("valid message rejected: %v", err)
	}
}
