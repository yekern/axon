package console

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/support"
)

// TokenCommand issues access/refresh tokens for the default JWT guard. It is a
// local development helper for exercising `.Auth()` routes; production usage
// requires an explicit --force flag.
type TokenCommand struct{}

// NewToken constructs the token:issue command.
func NewToken() *TokenCommand {
	return &TokenCommand{}
}

// Register attaches token:issue to the root command.
func (c *TokenCommand) Register(root *cobra.Command, boot func() (*axon.Application, error)) error {
	var tenant, roles string
	var force bool
	cmd := &cobra.Command{
		Use:   "token:issue <user-id>",
		Short: "签发演示 JWT(默认 guard;production 需 --force)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			if app.Env() == "production" && !force {
				return errors.New("token:issue: refusing to run in production without --force")
			}
			var roleList []string
			for _, r := range strings.Split(roles, ",") {
				if r = strings.TrimSpace(r); r != "" {
					roleList = append(roleList, r)
				}
			}
			id := &support.Identity{UserID: args[0], TenantID: tenant, Roles: roleList}
			access, refresh, err := app.JWT().Default().Sign(id)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "access_token=%s\nrefresh_token=%s\n", access, refresh)
			return nil
		},
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "token tenant_id")
	cmd.Flags().StringVar(&roles, "roles", "", "comma-separated roles")
	cmd.Flags().BoolVar(&force, "force", false, "allow issuing tokens in production")
	root.AddCommand(cmd)
	return nil
}
