package mail

import (
	"context"
	"testing"

	"github.com/yekern/axon/config"
)

func TestCoreLogDriver(t *testing.T) {
	sender, err := (logDriver{}).Open(&config.MailConfig{From: "from@example.test"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sender.Send(context.Background(), Message{
		To:      []string{"to@example.test"},
		Subject: "hello",
		Text:    "core mail",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := sender.Send(context.Background(), Message{Subject: "missing"}); err == nil {
		t.Fatal("Send without recipients/body should fail")
	}
}
