package bootstrap

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	"github.com/spf13/cobra"
)

func newKeygenCmd() *cobra.Command {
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
			// Print .env-compatible assignments: generated projects load a
			// gitignored .env automatically (config.toml references these via
			// ${AXON_APP_KEY} and ${AXON_JWT_GUARDS_DEFAULT_SECRET}).
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "AXON_APP_KEY=%s\n", appKey)
			fmt.Fprintf(out, "AXON_JWT_GUARDS_DEFAULT_SECRET=%s\n", secret)
			return nil
		},
	}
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
