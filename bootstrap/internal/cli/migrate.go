package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/queue"
)

func newMigrateCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	var force bool
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "apply pending goose migrations (migrations/*.sql)",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			if err := guardProduction("migrate", app, force); err != nil {
				return err
			}
			return runMigrate(app, connection, false)
		},
	}
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name (default database.default)")
	cmd.Flags().BoolVar(&force, "force", false, "allow running migrations in production")
	return cmd
}

func newMigrateRollbackCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	var force bool
	cmd := &cobra.Command{
		Use:   "migrate:rollback",
		Short: "roll back the latest migration",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			if err := guardProduction("migrate:rollback", app, force); err != nil {
				return err
			}
			return runMigrate(app, connection, true)
		},
	}
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name")
	cmd.Flags().BoolVar(&force, "force", false, "allow rolling back in production")
	return cmd
}

func newMigrateStatusCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	cmd := &cobra.Command{
		Use:   "migrate:status",
		Short: "list migrations and their run status",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			return runMigrateStatus(app, connection, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name")
	return cmd
}

func newMigrateFreshCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var connection string
	var force bool
	cmd := &cobra.Command{
		Use:   "migrate:fresh",
		Short: "drop all tables/views and run every migration from scratch",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			if err := guardProduction("migrate:fresh", app, force); err != nil {
				return err
			}
			ran, err := runMigrateFresh(app, connection)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%d migrations ran\n", ran); err != nil {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&connection, "connection", "", "target connection name")
	cmd.Flags().BoolVar(&force, "force", false, "allow dropping every table in production")
	return cmd
}

func guardProduction(action string, app *axon.Application, force bool) error {
	if app != nil && app.Env() == "production" && !force {
		return fmt.Errorf("%s: refusing to run in production without --force", action)
	}
	return nil
}

func migrationDB(app *axon.Application, connection string) (*gorm.DB, error) {
	if app == nil || app.Database() == nil {
		return nil, errors.New("migrate: database not available")
	}
	db := app.DB()
	if connection != "" {
		if !hasName(app.Database().Names(), connection) {
			return nil, fmt.Errorf("migrate: unknown connection %q", connection)
		}
		db = app.DB(connection)
	}
	if db == nil {
		return nil, errors.New("migrate: database not available")
	}
	return db, nil
}

func ensureFrameworkTables(app *axon.Application, db *gorm.DB) error {
	cfg := app.Config()
	if cfg == nil {
		return nil
	}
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
	return nil
}

func runMigrate(app *axon.Application, connection string, rollback bool) error {
	db, err := migrationDB(app, connection)
	if err != nil {
		return err
	}
	migrator := database.Migrator{DB: db, Dir: "./migrations"}
	if rollback {
		return migrator.Rollback(context.Background())
	}
	if _, err := migrator.Migrate(context.Background()); err != nil {
		return err
	}
	return ensureFrameworkTables(app, db)
}

func runMigrateFresh(app *axon.Application, connection string) (int, error) {
	db, err := migrationDB(app, connection)
	if err != nil {
		return 0, err
	}
	migrator := database.Migrator{DB: db, Dir: "./migrations"}
	ran, err := migrator.Fresh(context.Background())
	if err != nil {
		return ran, err
	}
	if err := ensureFrameworkTables(app, db); err != nil {
		return ran, err
	}
	return ran, nil
}

func runMigrateStatus(app *axon.Application, connection string, w io.Writer) error {
	db, err := migrationDB(app, connection)
	if err != nil {
		return err
	}
	statuses, err := (database.Migrator{DB: db, Dir: "./migrations"}).Status(context.Background())
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "Migration\tStatus\tApplied At"); err != nil {
		return err
	}
	for _, st := range statuses {
		status := "pending"
		appliedAt := ""
		if st.Applied {
			status = "ran"
			if !st.AppliedAt.IsZero() {
				appliedAt = st.AppliedAt.Format(time.RFC3339)
			}
		}
		name := st.Name
		if name == "" {
			name = strconv.FormatInt(st.Version, 10)
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", name, status, appliedAt); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func hasName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
