package auth

import "encoding/base64"

// encodeComponent encodes a cache-key component so variable values (user/tenant
// IDs) cannot inject the ':' delimiter or redis glob metacharacters into a
// key/prefix. base64.RawURLEncoding is delimiter-safe (no ':'/'*'/'?'/'[').
func encodeComponent(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}
