// Package ttl normalizes cache TTL values for all backends: zero uses the
// configured default, negative durations mean no expiry.
package ttl

import "time"

// Normalize applies the backend default and clamps negative durations to 0.
func Normalize(ttlValue, defaultTTL time.Duration) time.Duration {
	if ttlValue == 0 {
		ttlValue = defaultTTL
	}
	if ttlValue < 0 {
		return 0
	}
	return ttlValue
}
