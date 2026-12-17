package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/apidoc"
	"github.com/yekern/axon/bootstrap/internal/routerwire"
	"github.com/yekern/axon/bootstrap/internal/runtime"
)

func newDocsGenerateCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var outPath, format string
	cmd := &cobra.Command{
		Use:   "docs:generate",
		Short: "generate OpenAPI 3.0 JSON from route documentation metadata",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.ToLower(strings.TrimSpace(format)) != "json" {
				return fmt.Errorf("docs:generate: unsupported format %q (only json is supported)", format)
			}
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			doc, err := routerwire.BuildAPIDoc(app)
			if err != nil {
				return err
			}
			data, err := apidoc.MarshalJSON(doc)
			if err != nil {
				return err
			}
			if strings.TrimSpace(outPath) == "" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			dir := filepath.Dir(outPath)
			if dir != "." && dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return fmt.Errorf("docs:generate: create output dir: %w", err)
				}
			}
			if err := os.WriteFile(outPath, data, 0o644); err != nil {
				return fmt.Errorf("docs:generate: write %s: %w", outPath, err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&outPath, "out", "", "write OpenAPI document to file (default stdout)")
	cmd.Flags().StringVar(&format, "format", "json", "output format (json)")
	return cmd
}
