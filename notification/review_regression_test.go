package notification

import (
	"context"
	"testing"
)

func TestNilNotifierHandleAndDedupConfigured(t *testing.T) {
	var n *Notifier
	if err := n.Handle(context.Background(), nil); err == nil {
		t.Fatal("nil notifier Handle should error")
	}
	n2 := &Notifier{}
	if n2.DedupConfigured() {
		t.Fatal("fresh notifier should not report explicit dedup config")
	}
	n2.SetDedupStore(nil, 0)
	if !n2.DedupConfigured() {
		t.Fatal("SetDedupStore(nil) should mark dedup explicitly configured")
	}
}
