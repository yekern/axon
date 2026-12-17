package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/seed"
)

func newSeedCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var only string
	var force bool
	cmd := &cobra.Command{
		Use:   "seed",
		Short: "run registered database seeders",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Boot lazily so --help / flag parsing does not load config/DB.
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			if app != nil && app.Env() == "production" && !force {
				return errors.New("seed: refusing to run in production without --force")
			}
			var onlyList []string
			if cmd.Flags().Changed("only") {
				s := strings.TrimSpace(only)
				if s == "" {
					return errors.New("seed: --only requires a non-empty seeder name")
				}
				onlyList = []string{s}
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if app != nil {
				return app.Seeders().Run(ctx, onlyList...)
			}
			return seed.Run(ctx, onlyList...)
		},
	}
	cmd.Flags().StringVar(&only, "only", "", "run only the named seeder (comma-separated for multiple)")
	cmd.Flags().BoolVar(&force, "force", false, "allow running seeders in production")
	return cmd
}
