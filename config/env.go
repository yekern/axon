package config

import (
	"os"
	"reflect"
	"regexp"

	"github.com/mitchellh/mapstructure"
)

// Env reads an environment variable, returning def when it is unset or empty.
// It is the env() helper for business code (Laravel-style), independent of the
// config file.
func Env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// expandEnvHook replaces ${VAR} placeholders in string config values with the
// corresponding environment variable, so a TOML file can reference env
// explicitly — e.g. `key = "${AXON_APP_KEY}"` — instead of relying only on the
// implicit AutomaticEnv override. Applied during Unmarshal via a mapstructure
// DecodeHook.
var envPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandEnvHook() mapstructure.DecodeHookFunc {
	return func(from, to reflect.Type, data any) (any, error) {
		if from.Kind() != reflect.String || to.Kind() != reflect.String {
			return data, nil
		}
		// Only explicit ${VAR} placeholders are substituted; a literal '$' in a
		// password/secret (or shell-style $VAR) stays byte-for-byte intact.
		return expandEnvString(data.(string)), nil
	}
}

func expandEnvString(s string) string {
	return envPlaceholderRe.ReplaceAllStringFunc(s, func(match string) string {
		return os.Getenv(match[2 : len(match)-1])
	})
}

// decodeHooks composes the placeholder hook with the string→duration and
// string→slice hooks viper uses by default — passing a DecodeHook replaces the
// built-ins, so they must be re-added or fields like cache.default_ttl and
// queue.nsq.nsqd stop decoding.
func decodeHooks() mapstructure.DecodeHookFunc {
	return mapstructure.ComposeDecodeHookFunc(
		expandEnvHook(),
		mapstructure.StringToTimeDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
	)
}
