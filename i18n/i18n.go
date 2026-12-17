// Package i18n localizes messages via go-i18n over TOML message files, shared
// by HTTP (Context.T), error codes (MsgID), and non-HTTP channels (SMS, mail,
// queue, cron) — i18n.md.
package i18n

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"

	"github.com/yekern/axon/config"
)

type langKey struct{}

// Manager wraps a go-i18n bundle with a default language.
type Manager struct {
	bundle      *i18n.Bundle
	defaultLang language.Tag
}

// New loads the TOML message files under cfg.Dir for every configured language
// (plus the default); a missing or malformed file fails startup (i18n.md §2).
func New(cfg config.I18nConfig) (*Manager, error) {
	bundle := i18n.NewBundle(language.Make(cfg.Default))
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)

	langs := appendUnique(append([]string(nil), cfg.Languages...), cfg.Default)
	for _, lang := range langs {
		path := filepath.Join(cfg.Dir, lang+".toml")
		if _, err := bundle.LoadMessageFile(path); err != nil {
			return nil, fmt.Errorf("i18n: load %s: %w", path, err)
		}
	}
	return &Manager{bundle: bundle, defaultLang: language.Make(cfg.Default)}, nil
}

// T translates msgID using the language carried in ctx (default language when
// unset).
func (m *Manager) T(ctx context.Context, msgID string, args ...any) string {
	return m.TLang(LangFromContext(ctx), msgID, args...)
}

// TLang translates with an explicit language (non-HTTP channels).
func (m *Manager) TLang(lang, msgID string, args ...any) string {
	loc := i18n.NewLocalizer(m.bundle, lang, m.defaultLang.String())
	data := templateData(args)
	lc := &i18n.LocalizeConfig{MessageID: msgID, TemplateData: data}
	if n, ok := pluralCount(data); ok {
		lc.PluralCount = n
	}
	msg, err := loc.Localize(lc)
	if err != nil {
		// go-i18n can return a default-language message together with
		// MessageNotFoundErr for the requested language; keep that fallback
		// instead of discarding it.
		if msg != "" {
			var notFound *i18n.MessageNotFoundErr
			if errors.As(err, &notFound) {
				return msg
			}
		}
		return msgID // untranslated → return the key verbatim
	}
	return msg
}

// WithLang stores the language in ctx.
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langKey{}, lang)
}

// LangFromContext returns the ctx language, or "" when unset.
func LangFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(langKey{}).(string); ok {
		return v
	}
	return ""
}

// templateData turns args into a template map: a single map passes through,
// otherwise args are key-value pairs (msgID, "name", "World").
func templateData(args []any) map[string]any {
	if len(args) == 0 {
		return nil
	}
	if len(args) == 1 {
		switch m := args[0].(type) {
		case map[string]any:
			return m
		case map[string]string:
			out := make(map[string]any, len(m))
			for k, v := range m {
				out[k] = v
			}
			return out
		}
	}
	m := make(map[string]any, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		if k, ok := args[i].(string); ok {
			m[k] = args[i+1]
		}
	}
	return m
}

// pluralCount extracts the plural quantity from the "Count" key and normalizes
// it to types accepted by go-i18n (signed integers or decimal/string operands).
func pluralCount(data map[string]any) (any, bool) {
	if data == nil {
		return nil, false
	}
	switch v := data["Count"].(type) {
	case int:
		return v, true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		return normalizeUint(uint64(v)), true
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		return normalizeUint(v), true
	case float32:
		return normalizeFloat(float64(v)), true
	case float64:
		return normalizeFloat(v), true
	case string:
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return v, true
		}
	}
	return nil, false
}

func normalizeUint(v uint64) any {
	if v <= math.MaxInt64 {
		return int64(v)
	}
	return strconv.FormatUint(v, 10)
}

func normalizeFloat(v float64) any {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	if v == math.Trunc(v) && v >= math.MinInt64 && v <= math.MaxInt64 {
		return int64(v)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func appendUnique(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}
