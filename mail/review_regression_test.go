package mail

import "testing"

func TestValidateAttachmentContentTypeRejectsCRLF(t *testing.T) {
	msg := Message{
		To:   []string{"a@example.com"},
		Text: "body",
		Attachments: []Attachment{{
			Filename:    "a.txt",
			ContentType: "text/plain\r\nX-Injected: 1",
			Data:        []byte("x"),
		}},
	}
	if err := validateMessage(msg); err == nil {
		t.Fatal("attachment ContentType with CR/LF was accepted")
	}
	msg.Attachments[0].ContentType = "text/plain"
	if err := validateMessage(msg); err != nil {
		t.Fatalf("valid attachment rejected: %v", err)
	}
}
