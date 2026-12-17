package util

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsBlank reports whether s is empty or contains only whitespace.
func IsBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

// Default returns fallback when s is blank; otherwise it returns s unchanged.
func Default(s, fallback string) string {
	if IsBlank(s) {
		return fallback
	}
	return s
}

// Truncate limits s to at most max runes. When s is longer, suffix is appended
// and included in the max rune budget. If suffix itself is not shorter than
// max, only the first max runes of s are returned. max <= 0 returns "".
func Truncate(s string, max int, suffix string) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	suffixRunes := []rune(suffix)
	if len(suffixRunes) >= max {
		return string(runes[:max])
	}
	return string(runes[:max-len(suffixRunes)]) + suffix
}

// SplitAndTrim splits s by sep, trims whitespace around every part, and drops
// empty parts. An empty input returns an empty non-nil slice.
func SplitAndTrim(s, sep string) []string {
	if s == "" {
		return []string{}
	}
	parts := strings.Split(s, sep)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// JoinNonEmpty joins non-blank parts (whitespace-only parts are skipped) with
// sep. Non-blank parts are preserved as provided.
func JoinNonEmpty(sep string, parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if !IsBlank(part) {
			out = append(out, part)
		}
	}
	return strings.Join(out, sep)
}

// HasAnyPrefix reports whether s starts with at least one prefix.
func HasAnyPrefix(s string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// HasAnySuffix reports whether s ends with at least one suffix.
func HasAnySuffix(s string, suffixes ...string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(s, suffix) {
			return true
		}
	}
	return false
}

// ContainsAny reports whether s contains at least one substring.
func ContainsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// ReverseString returns s reversed by Unicode code points.
func ReverseString(s string) string {
	runes := []rune(s)
	for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
		runes[i], runes[j] = runes[j], runes[i]
	}
	return string(runes)
}

// ToSnakeCase converts a common identifier (PascalCase, camelCase, kebab-case,
// snake_case or space-separated) to lower snake_case. It preserves runs of
// acronyms, so "HTTPServer" becomes "http_server" and "userID" becomes
// "user_id".
func ToSnakeCase(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	runes := []rune(s)
	needUnderscore := false
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			if b.Len() > 0 {
				needUnderscore = true
			}
			continue
		}
		if unicode.IsUpper(r) {
			if b.Len() > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				prevLowerDigit := unicode.IsLower(prev) || unicode.IsDigit(prev)
				prevUpper := unicode.IsUpper(prev)
				if needUnderscore || prevLowerDigit || (prevUpper && nextLower) {
					b.WriteByte('_')
				}
			}
			needUnderscore = false
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		if needUnderscore {
			needUnderscore = false
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return strings.Trim(b.String(), "_")
}

// ToPascalCase converts separators (_, -, ., spaces) into words and uppercases
// the first rune of each word while preserving the rest, so "user_order"
// becomes "UserOrder", "userID" becomes "UserID" and "HTTPServer" stays
// "HTTPServer".
func ToPascalCase(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || unicode.IsSpace(r)
	})
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		r, size := utf8.DecodeRuneInString(part)
		b.WriteRune(unicode.ToUpper(r))
		b.WriteString(part[size:])
	}
	return b.String()
}

// ToCamelCase is ToPascalCase with the first rune lowercased.
func ToCamelCase(s string) string {
	pascal := ToPascalCase(s)
	if pascal == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(pascal)
	return string(unicode.ToLower(r)) + pascal[size:]
}

// ToKebabCase converts an identifier to lower kebab-case.
func ToKebabCase(s string) string {
	return strings.ReplaceAll(ToSnakeCase(s), "_", "-")
}
