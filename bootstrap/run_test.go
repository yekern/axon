package bootstrap

import (
	"bytes"
	"strings"
	"testing"
)

func TestGenerateKeys(t *testing.T) {
	appKey, err := generateAppKey()
	if err != nil {
		t.Fatalf("generateAppKey: %v", err)
	}
	if !strings.HasPrefix(appKey, "base64:") {
		t.Fatalf("app.key missing base64 prefix: %q", appKey)
	}
	secret, err := generateSecret()
	if err != nil {
		t.Fatalf("generateSecret: %v", err)
	}
	if len(secret) < 32 {
		t.Fatalf("jwt.secret too short: %d", len(secret))
	}
}

func TestNewRootCommandSubcommands(t *testing.T) {
	root, err := NewRootCommand(Options{Name: "test", Version: "0.0.0"})
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	for _, want := range []string{"serve", "migrate", "migrate:rollback", "routes:list", "key:generate"} {
		if !names[want] {
			t.Fatalf("missing subcommand %q", want)
		}
	}
}

func TestKeygenCmdStandalone(t *testing.T) {
	cmd := newKeygenCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "app.key = base64:") || !strings.Contains(out, "jwt.secret = ") {
		t.Fatalf("unexpected keygen output: %q", out)
	}
}
