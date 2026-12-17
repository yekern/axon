package config

import "os"

// Env reads an environment variable, returning def when it is unset or empty.
// It is the env() helper for business code (Laravel-style), independent of the
// config file.
func Env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}
