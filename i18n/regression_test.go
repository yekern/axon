package i18n

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yekern/axon/config"
)

func TestMissingTranslationFallsBackToDefaultLocale(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zh.toml"), []byte("hello = \"你好\"\nzh_only = \"仅中文\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "en.toml"), []byte("hello = \"Hello\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.TLang("en", "zh_only"); got != "仅中文" {
		t.Fatalf("TLang(en, zh_only) = %q, want default-language fallback 仅中文", got)
	}
	if got := m.TLang("en", "missing.key"); got != "missing.key" {
		t.Fatalf("TLang missing key = %q, want key verbatim", got)
	}
}
