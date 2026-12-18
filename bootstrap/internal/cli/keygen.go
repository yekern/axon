package cli

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"regexp"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"
)

var keygenPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)`)

func newKeygenCmd(configPathFns ...func() string) *cobra.Command {
	return &cobra.Command{
		Use:   "key:generate",
		Short: "generate app.key and jwt.secret",
		RunE: func(cmd *cobra.Command, args []string) error {
			appKey, err := generateAppKey()
			if err != nil {
				return err
			}
			secret, err := generateSecret()
			if err != nil {
				return err
			}
			// Print .env-compatible assignments: follow the active placeholders
			// in config.toml (e.g. ${APP_KEY}/${JWT_SECRET}, or legacy
			// ${AXON_APP_KEY}/${AXON_JWT_GUARDS_DEFAULT_SECRET}). When the config
			// cannot be read or a value has no placeholder, fall back to the
			// legacy AXON_* names, which still override via Viper AutomaticEnv.
			path := "config.toml"
			if len(configPathFns) > 0 && configPathFns[0] != nil {
				if p := configPathFns[0](); p != "" {
					path = p
				}
			}
			appVars, jwtVars := keygenEnvNames(path)
			out := cmd.OutOrStdout()
			for _, name := range appVars {
				fmt.Fprintf(out, "%s=%s\n", name, appKey)
			}
			for _, name := range jwtVars {
				fmt.Fprintf(out, "%s=%s\n", name, secret)
			}
			return nil
		},
	}
}

// keygenEnvNames discovers placeholder variable names from the active TOML
// values for app.key and the default JWT guard secret. Comments and unparsable
// configs fall back to the legacy AXON_* names.
func keygenEnvNames(path string) ([]string, []string) {
	legacyApp := []string{"AXON_APP_KEY"}
	legacyJWT := []string{"AXON_JWT_GUARDS_DEFAULT_SECRET"}
	b, err := os.ReadFile(path)
	if err != nil {
		return legacyApp, legacyJWT
	}
	var raw map[string]any
	if _, err := toml.Decode(string(b), &raw); err != nil {
		return legacyApp, legacyJWT
	}
	appVars := placeholderNames(lookupConfigString(raw, "app", "key"))
	if len(appVars) == 0 {
		appVars = legacyApp
	}
	jwtValue := lookupConfigString(raw, "jwt", "guards", "default", "secret")
	if jwtValue == "" {
		jwtValue = lookupConfigString(raw, "jwt", "secret")
	}
	jwtVars := placeholderNames(jwtValue)
	if len(jwtVars) == 0 {
		jwtVars = legacyJWT
	}
	return appVars, jwtVars
}

func lookupConfigString(raw map[string]any, path ...string) string {
	var cur any = raw
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[key]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

func placeholderNames(value string) []string {
	if value == "" {
		return nil
	}
	matches := keygenPlaceholderRe.FindAllStringSubmatch(value, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func generateAppKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "base64:" + base64.StdEncoding.EncodeToString(b), nil
}

func generateSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
