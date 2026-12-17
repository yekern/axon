package bootstrap

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/queue"
)

func newMigrateCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	cmd := &cobra.Command{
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
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name (default database.default)")
	return cmd
}

func newMigrateRollbackCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	cmd := &cobra.Command{
		Use:   "migrate:rollback",
		Short: "roll back the latest migration",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			return runMigrate(app, connection, true)
		},
	}
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name")
	return cmd
}

func runMigrate(app *axon.Application, connection string, rollback bool) error {
	db := app.DB()
	if connection != "" {
		if !hasName(app.Database().Names(), connection) {
			return fmt.Errorf("migrate: unknown connection %q", connection)
		}
		db = app.DB(connection)
	}
	if db == nil {
		return errors.New("migrate: database not available")
	}
	if rollback {
		return database.RollbackMigration(db, "./migrations")
	}
	if err := database.RunMigrations(db, "./migrations"); err != nil {
		return err
	}
	// Framework-managed schema for the database queue driver (idempotent,
	// respects queue.database.table). Rollback never drops queue data.
	if cfg := app.Config(); cfg != nil {
		if cfg.Queue.Driver == "database" {
			if err := queue.EnsureDatabaseQueueTable(db, cfg.Queue.Database.Table); err != nil {
				return err
			}
		}
		if cfg.Cache.Driver == "database" {
			if err := cache.EnsureDatabaseCacheTable(db, cfg.Cache.Database.Table); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
