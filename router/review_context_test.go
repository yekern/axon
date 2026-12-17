package router

import "testing"

func TestContextWithoutRouterIsSafe(t *testing.T) {
	c := &Context{}
	if got := c.T("validation.required"); got != "validation.required" {
		t.Fatalf("T without router = %q", got)
	}
	if got := c.URL(); got == nil {
		t.Fatal("URL() returned nil")
	} else if _, err := got.To("x", nil); err == nil {
		t.Fatal("URL().To without router should error")
	}
}
