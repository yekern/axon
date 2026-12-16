package scaffold

import "strings"

// toSnake converts a name to snake_case (PascalCase and snake_case inputs both
// normalize). It mirrors lancet strutil's snake conversion without taking the
// dependency.
func toSnake(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
				prevLower := prev >= 'a' && prev <= 'z'
				prevUpper := prev >= 'A' && prev <= 'Z'
				// "UserOrder"→user_order, "userID"→user_id, "HTTPServer"→http_server
				if prevLower || (prevUpper && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(r - 'A' + 'a')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// toPascal converts a name to PascalCase (snake_case input → CamelCase; an
// already-PascalCase input is preserved).
func toPascal(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '_' || r == '-' || r == ' ' || r == '.'
	})
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		b.WriteString(p[1:])
	}
	return b.String()
}
