package validate

import (
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
)

func TestStructPanicDoesNotLeakLock(t *testing.T) {
	v := New(nil)
	type badTag struct {
		S string `validate:"nosuchrule"`
	}
	errs := v.Struct(badTag{S: "x"})
	if len(errs) != 1 || errs[0].Tag != "invalid" {
		t.Fatalf("undefined rule errors = %+v, want one invalid error", errs)
	}
	done := make(chan struct{})
	go func() {
		_ = v.Register("even", func(fl validator.FieldLevel) bool { return true }, "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Register deadlocked after Struct panic (RLock leak)")
	}
}

func TestReregisterRuleUpdatesCachedTypes(t *testing.T) {
	type req struct {
		S string `json:"s" validate:"even"`
	}
	v := New(nil)
	oldOK := func(fl validator.FieldLevel) bool { return fl.Field().String() == "old-ok" }
	newOK := func(fl validator.FieldLevel) bool { return fl.Field().String() == "new-ok" }
	if err := v.Register("even", oldOK, ""); err != nil {
		t.Fatal(err)
	}
	if errs := v.Struct(req{S: "old-ok"}); len(errs) != 0 {
		t.Fatalf("old rule valid case: %+v", errs)
	}
	if errs := v.Struct(req{S: "new-ok"}); len(errs) == 0 {
		t.Fatal("old rule accepted new-ok")
	}
	if err := v.Register("even", newOK, ""); err != nil {
		t.Fatal(err)
	}
	if errs := v.Struct(req{S: "new-ok"}); len(errs) != 0 {
		t.Fatalf("new rule rejected new-ok (stale type cache): %+v", errs)
	}
	if errs := v.Struct(req{S: "old-ok"}); len(errs) == 0 {
		t.Fatal("stale old rule still active after re-register")
	}
}
