package bootstrap

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/database"
)

func newMigrateCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	migrate := &cobra.Command{
		Use:   "migrate",
		Short: "apply pending versioned migrations (migrations/*.up.sql)",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			return runMigrate(app, connection, false)
		},
	}
	migrate.Flags().StringVar(&connection, "connection", "", "target connection name (default database.default)")

	var rollbackConn string
	rollback := &cobra.Command{
		Use:   "migrate:rollback",
		Short: "roll back the latest migration",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			return runMigrate(app, rollbackConn, true)
		},
	}
	rollback.Flags().StringVar(&rollbackConn, "connection", "", "target connection name")
	migrate.AddCommand(rollback)
	return migrate
}

func runMigrate(app *axon.Application, connection string, rollback bool) error {
	db := app.DB()
	if connection != "" {
		db = app.DB(connection)
	}
	if db == nil {
		return errors.New("migrate: database not available")
	}
	if rollback {
		return database.RollbackMigration(db, "./migrations")
	}
	return database.RunMigrations(db, "./migrations")
}
