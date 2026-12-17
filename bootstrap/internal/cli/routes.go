package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/router"
)

func newRoutesCmd(boot func() (*axon.Application, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "routes:list",
		Short: "list registered routes with auth/permission metadata",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			for _, rt := range app.Router().Routes() {
				meta := ""
				if rt.Name != "" {
					meta += " name=" + rt.Name
				}
				switch rt.Auth {
				case router.AuthRequired:
					meta += " auth=required"
				case router.AuthOptional:
					meta += " auth=optional"
				}
				if len(rt.Permissions) > 0 {
					meta += " perms=" + strings.Join(rt.Permissions, ",")
				}
				cmd.Printf("%-8s %-30s%s\n", rt.Method, rt.Path, meta)
			}
			return nil
		},
	}
}
