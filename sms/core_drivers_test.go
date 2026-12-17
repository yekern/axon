package sms

import (
	"context"
	"testing"

	"github.com/yekern/axon/config"
)

func TestCoreLogDriver(t *testing.T) {
	sender, err := (logDriver{}).Open(&config.SmsConfig{DefaultSign: "Axon"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	res, err := sender.Send(context.Background(), SendRequest{
		Phones:     []string{"+10000000000"},
		TemplateID: "welcome",
		ParamsMap:  map[string]string{"code": "1234"},
	})
	if err != nil || res == nil || res.Success != 1 {
		t.Fatalf("Send = %+v, %v", res, err)
	}
	if _, err := sender.Send(context.Background(), SendRequest{}); err == nil {
		t.Fatal("Send without phones should fail")
	}
}
