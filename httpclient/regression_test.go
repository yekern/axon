package httpclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/yekern/axon/httpclient"
)

func TestErrorURLRedactsCredentialQueryParams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()

	c := httpclient.New(fastConfig(), zap.NewNop())
	var out map[string]any
	err := c.Get(context.Background(), srv.URL+"/x?access_key=AKSECRET&secret_key=SKSECRET&api-key=K1", &out)
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
	msg := err.Error()
	for _, secret := range []string{"AKSECRET", "SKSECRET", "K1"} {
		if strings.Contains(msg, secret) {
			t.Fatalf("error leaked %q: %s", secret, msg)
		}
	}
	if !strings.Contains(msg, "***") {
		t.Fatalf("error missing masked marker: %s", msg)
	}
}
