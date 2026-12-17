package reencrypt

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap/internal/runtime"
	"github.com/yekern/axon/crypt"
)

type reencryptOptions struct {
	connection   string
	table        string
	columns      []string
	idColumn     string
	batchSize    int
	dryRun       bool
	force        bool
	production   bool
	backupFile   string
	errorFile    string
	rollbackFile string
}

func guardReencryptProduction(opts reencryptOptions) error {
	if opts.production && !opts.dryRun && !opts.force {
		return errors.New("crypt:reencrypt: refusing to modify data in production without --force")
	}
	return nil
}

var reencryptColumnIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var reencryptTableIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// NewCommand builds the crypt:reencrypt command using the supplied lazy boot callback.
func NewCommand(boot func() (*axon.Application, error)) *cobra.Command {
	return newReencryptCmd(boot)
}

func newReencryptCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var opts reencryptOptions
	cmd := &cobra.Command{
		Use:     "crypt:reencrypt",
		Aliases: []string{"reencrypt"},
		Short:   "re-encrypt crypt.Encrypted table columns with the current keyring key",
		Long: "Scans a table's ciphertext columns in id order, decrypts values with the " +
			"current/previous keyring, and rewrites values that are not encrypted with the " +
			"current key id. Already-current rows are skipped (idempotent). Each batch is " +
			"transactional; --backup-file records a rollback journal, and --rollback-file " +
			"restores it. Use --dry-run to validate without modifying data.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := boot()
			if err != nil {
				return err
			}
			defer runtime.ShutdownBooted()
			db, err := migrationDB(app, opts.connection)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			cfg := app.Config()
			opts.production = cfg != nil && cfg.App.Env == "production"
			if err := guardReencryptProduction(opts); err != nil {
				return err
			}
			if strings.TrimSpace(opts.rollbackFile) != "" {
				return runReencryptRollback(ctx, cmd.OutOrStdout(), db, opts)
			}
			if cfg == nil {
				return errors.New("crypt:reencrypt: configuration unavailable")
			}
			var cipher *crypt.Cipher
			if app.Cipher() != nil {
				cipher = app.Cipher()
			} else {
				cipher, err = crypt.NewCipherFromConfig(cfg.App.Key, cfg.App.PreviousKey, cfg.App.PreviousKeys)
				if err != nil {
					return fmt.Errorf("crypt:reencrypt: %w", err)
				}
			}
			return runReencrypt(ctx, cmd.OutOrStdout(), db, cipher, opts)
		},
	}
	cmd.Flags().StringVar(&opts.connection, "connection", "", "database connection name (default database.default)")
	cmd.Flags().StringVar(&opts.table, "table", "", "table to scan (required unless --rollback-file)")
	cmd.Flags().StringSliceVar(&opts.columns, "column", nil, "ciphertext column(s) to re-encrypt; repeat or comma-separate")
	cmd.Flags().StringVar(&opts.idColumn, "id-column", "id", "primary/id column used for ordering and updates")
	cmd.Flags().IntVar(&opts.batchSize, "batch-size", 100, "rows per transactional batch")
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "validate and report without modifying data")
	cmd.Flags().BoolVar(&opts.force, "force", false, "allow destructive re-encrypt/rollback in production")
	cmd.Flags().StringVar(&opts.backupFile, "backup-file", "", "append JSONL rollback journal for updated rows")
	cmd.Flags().StringVar(&opts.errorFile, "error-file", "", "append JSONL failure records")
	cmd.Flags().StringVar(&opts.rollbackFile, "rollback-file", "", "restore values from a previous --backup-file journal")
	return cmd
}

func validateReencryptOptions(opts reencryptOptions) error {
	if opts.batchSize <= 0 {
		return fmt.Errorf("crypt:reencrypt: batch-size must be > 0, got %d", opts.batchSize)
	}
	if !reencryptTableIdent.MatchString(opts.table) {
		return fmt.Errorf("crypt:reencrypt: invalid table %q", opts.table)
	}
	if !reencryptColumnIdent.MatchString(opts.idColumn) {
		return fmt.Errorf("crypt:reencrypt: invalid id-column %q", opts.idColumn)
	}
	if len(opts.columns) == 0 {
		return errors.New("crypt:reencrypt: at least one --column is required")
	}
	seen := make(map[string]bool, len(opts.columns))
	for _, raw := range opts.columns {
		col := strings.TrimSpace(raw)
		if !reencryptColumnIdent.MatchString(col) {
			return fmt.Errorf("crypt:reencrypt: invalid column %q", raw)
		}
		if col == opts.idColumn {
			return fmt.Errorf("crypt:reencrypt: id-column %q cannot also be a ciphertext column", col)
		}
		if seen[col] {
			return fmt.Errorf("crypt:reencrypt: duplicate column %q", col)
		}
		seen[col] = true
	}
	return nil
}

// reencryptJournalWrite and reencryptJournalSync are seams used by tests to
// simulate partial journal writes / durability failures. Production writes the
// whole batch in one call and fsyncs before the DB transaction commits.
func normalizeColumns(columns []string) []string {
	out := make([]string, 0, len(columns))
	for _, raw := range columns {
		if col := strings.TrimSpace(raw); col != "" {
			out = append(out, col)
		}
	}
	return out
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

func hasName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}
