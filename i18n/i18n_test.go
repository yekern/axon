package i18n

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/yekern/axon/config"
)

func testManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zh.toml"), []byte(`
hello = "你好"
greeting = "你好，{{.Name}}"
cats = { one = "1 只猫", other = "{{.Count}} 只猫" }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "en.toml"), []byte(`
hello = "Hello"
greeting = "Hello, {{.Name}}"
cats = { one = "1 cat", other = "{{.Count}} cats" }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestT(t *testing.T) {
	m := testManager(t)
	ctx := WithLang(context.Background(), "zh")
	if got := m.T(ctx, "hello"); got != "你好" {
		t.Fatalf("T = %q", got)
	}
	if got := m.T(ctx, "greeting", "Name", "World"); got != "你好，World" {
		t.Fatalf("T(template) = %q", got)
	}
}

func TestPlural(t *testing.T) {
	m := testManager(t)
	ctx := WithLang(context.Background(), "en")
	if got := m.T(ctx, "cats", "Count", 3); got != "3 cats" {
		t.Fatalf("plural = %q", got)
	}
	if got := m.T(ctx, "cats", "Count", 1); got != "1 cat" {
		t.Fatalf("plural(one) = %q", got)
	}
	for _, n := range []any{int32(1), uint(1), uint64(1), float64(1), "1"} {
		if got := m.T(ctx, "cats", "Count", n); got != "1 cat" {
			t.Fatalf("plural(%T=%v) = %q, want 1 cat", n, n, got)
		}
	}
	if got := m.T(ctx, "cats", "Count", float64(3)); got != "3 cats" {
		t.Fatalf("plural(float64 3) = %q", got)
	}
}

func TestTemplateDataStringMap(t *testing.T) {
	m := testManager(t)
	if got := m.TLang("zh", "greeting", map[string]string{"Name": "World"}); got != "你好，World" {
		t.Fatalf("map[string]string template = %q, want 你好，World", got)
	}
}

func TestTLang(t *testing.T) {
	m := testManager(t)
	if got := m.TLang("en", "hello"); got != "Hello" {
		t.Fatalf("TLang(en) = %q", got)
	}
	if got := m.TLang("zh", "hello"); got != "你好" {
		t.Fatalf("TLang(zh) = %q", got)
	}
}

func TestLangResolve(t *testing.T) {
	m := testManager(t)
	// an unknown language falls back to the bundle's default (zh)
	if got := m.TLang("fr", "hello"); got != "你好" {
		t.Fatalf("fallback = %q, want 你好", got)
	}
}

func TestMissingLocale(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zh.toml"), []byte(`hello = "你好"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: dir}); err == nil {
		t.Fatal("missing en.toml should fail startup")
	}
}
