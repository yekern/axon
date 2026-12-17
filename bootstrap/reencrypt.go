package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yekern/axon"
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

type reencryptRow struct {
	id   string
	cols []sql.NullString
}

type reencryptJournalEntry struct {
	Version  int               `json:"version"`
	Table    string            `json:"table"`
	IDColumn string            `json:"id_column"`
	ID       string            `json:"id"`
	Old      map[string]string `json:"old"`
	New      map[string]string `json:"new"`
}

type reencryptFailure struct {
	Table  string `json:"table"`
	ID     string `json:"id"`
	Column string `json:"column"`
	Error  string `json:"error"`
}

var reencryptColumnIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var reencryptTableIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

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
			defer shutdownBooted()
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
var reencryptJournalWrite = func(f *os.File, data []byte) error {
	n, err := f.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}
var reencryptJournalSync = func(f *os.File) error { return f.Sync() }

func encodeReencryptJournal(entries []reencryptJournalEntry) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, entry := range entries {
		if err := enc.Encode(entry); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func truncateReencryptJournal(f *os.File, size int64) error {
	if f == nil || size < 0 {
		return nil
	}
	if err := f.Truncate(size); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	return reencryptJournalSync(f)
}

func normalizeColumns(columns []string) []string {
	out := make([]string, 0, len(columns))
	for _, raw := range columns {
		if col := strings.TrimSpace(raw); col != "" {
			out = append(out, col)
		}
	}
	return out
}

type reencryptReporter struct {
	out      io.Writer
	table    string
	failFile *os.File
}

func newReencryptReporter(out io.Writer, table, errorFile string) (*reencryptReporter, error) {
	if out == nil {
		out = io.Discard
	}
	r := &reencryptReporter{out: out, table: table}
	if strings.TrimSpace(errorFile) != "" {
		f, err := os.OpenFile(errorFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, fmt.Errorf("crypt:reencrypt: open error file: %w", err)
		}
		r.failFile = f
	}
	return r, nil
}

func (r *reencryptReporter) Close() error {
	if r.failFile != nil {
		return r.failFile.Close()
	}
	return nil
}

func (r *reencryptReporter) failure(id, column string, err error) error {
	if err == nil {
		return nil
	}
	if r.failFile != nil {
		enc := json.NewEncoder(r.failFile)
		rec := reencryptFailure{Table: r.table, ID: id, Column: column, Error: err.Error()}
		if werr := enc.Encode(rec); werr != nil {
			return fmt.Errorf("crypt:reencrypt: write failure record: %w", werr)
		}
	}
	return err
}

func queryReencryptBatch(ctx context.Context, db *gorm.DB, opts reencryptOptions, offset int) ([]reencryptRow, error) {
	selectCols := append([]string{opts.idColumn}, opts.columns...)
	rows, err := db.WithContext(ctx).
		Table(opts.table).
		Select(strings.Join(selectCols, ", ")).
		Order(opts.idColumn + " ASC").
		Limit(opts.batchSize).
		Offset(offset).
		Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []reencryptRow
	for rows.Next() {
		dest := make([]sql.NullString, len(selectCols))
		ptrs := make([]any, len(dest))
		for i := range dest {
			ptrs[i] = &dest[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		if !dest[0].Valid {
			return nil, errors.New("row has NULL id column")
		}
		cols := make([]sql.NullString, len(opts.columns))
		copy(cols, dest[1:])
		batch = append(batch, reencryptRow{id: dest[0].String, cols: cols})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return batch, nil
}

type reencryptPending struct {
	id     string
	old    map[string]sql.NullString
	values map[string]string
}

func runReencrypt(ctx context.Context, out io.Writer, db *gorm.DB, cipher *crypt.Cipher, opts reencryptOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db == nil {
		return errors.New("crypt:reencrypt: database unavailable")
	}
	if cipher == nil {
		return errors.New("crypt:reencrypt: cipher unavailable")
	}
	opts.columns = normalizeColumns(opts.columns)
	if err := validateReencryptOptions(opts); err != nil {
		return err
	}
	if err := guardReencryptProduction(opts); err != nil {
		return err
	}
	reporter, err := newReencryptReporter(out, opts.table, opts.errorFile)
	if err != nil {
		return err
	}
	defer reporter.Close()

	var backupFile *os.File
	if strings.TrimSpace(opts.backupFile) != "" && !opts.dryRun {
		backupFile, err = os.OpenFile(opts.backupFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return fmt.Errorf("crypt:reencrypt: open backup file: %w", err)
		}
		defer backupFile.Close()
	}

	mode := "reencrypt"
	if opts.dryRun {
		mode = "dry-run"
	}
	totalScanned, totalRows, totalCols, totalSkipped, totalFailures := 0, 0, 0, 0, 0
	offset, batchNo := 0, 0
	for {
		batch, err := queryReencryptBatch(ctx, db, opts, offset)
		if err != nil {
			return fmt.Errorf("crypt:reencrypt: query batch: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		batchNo++
		scanned := len(batch)
		var pending []reencryptPending
		batchSkipped, batchRows, batchCols := 0, 0, 0
		var firstErr error
		var firstID, firstColumn string
		for _, row := range batch {
			p := reencryptPending{id: row.id, old: make(map[string]sql.NullString), values: make(map[string]string)}
			for i, col := range opts.columns {
				cell := row.cols[i]
				if !cell.Valid {
					continue // NULL columns remain NULL
				}
				old := cell.String
				needed, err := cipher.NeedsReencrypt(old)
				if err != nil {
					firstErr = fmt.Errorf("row %s column %s: parse ciphertext: %w", row.id, col, err)
					firstID, firstColumn = row.id, col
					break
				}
				if !needed {
					batchSkipped++
					continue
				}
				plain, err := cipher.Decrypt(old)
				if err != nil {
					firstErr = fmt.Errorf("row %s column %s: decrypt: %w", row.id, col, err)
					firstID, firstColumn = row.id, col
					break
				}
				enc, err := cipher.Encrypt(plain)
				if err != nil {
					firstErr = fmt.Errorf("row %s column %s: encrypt: %w", row.id, col, err)
					firstID, firstColumn = row.id, col
					break
				}
				p.old[col] = cell
				p.values[col] = enc
			}
			if firstErr != nil {
				break
			}
			if len(p.values) > 0 {
				pending = append(pending, p)
				batchRows++
				batchCols += len(p.values)
			}
		}
		if firstErr != nil {
			totalFailures++
			_ = reporter.failure(firstID, firstColumn, firstErr)
			fmt.Fprintf(reporter.out, "%s batch=%d scanned=%d rows=%d columns=%d skipped=%d failures=%d\n",
				mode, batchNo, scanned, batchRows, batchCols, batchSkipped, 1)
			fmt.Fprintf(reporter.out, "%s summary scanned=%d updated_rows=%d updated_columns=%d skipped=%d failures=%d\n",
				mode, totalScanned+scanned, totalRows, totalCols, totalSkipped+batchSkipped, totalFailures)
			return fmt.Errorf("crypt:reencrypt: batch %d rolled back: %w", batchNo, firstErr)
		}
		if !opts.dryRun && len(pending) > 0 {
			backupOffset := int64(-1)
			txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if backupFile != nil {
					info, err := backupFile.Stat()
					if err != nil {
						return fmt.Errorf("stat backup journal: %w", err)
					}
					backupOffset = info.Size()
					entries := make([]reencryptJournalEntry, 0, len(pending))
					for _, p := range pending {
						old := make(map[string]string, len(p.old))
						for col, cell := range p.old {
							if cell.Valid {
								old[col] = cell.String
							}
						}
						entries = append(entries, reencryptJournalEntry{
							Version: 1, Table: opts.table, IDColumn: opts.idColumn, ID: p.id,
							Old: old, New: p.values,
						})
					}
					data, err := encodeReencryptJournal(entries)
					if err != nil {
						return fmt.Errorf("encode backup journal: %w", err)
					}
					// The journal batch is written and fsynced before the DB
					// transaction commits. A crash after commit therefore never
					// loses rollback records; a transaction failure after the
					// write truncates the journal back to its prior offset.
					if err := reencryptJournalWrite(backupFile, data); err != nil {
						return fmt.Errorf("write backup journal: %w", err)
					}
					if err := reencryptJournalSync(backupFile); err != nil {
						return fmt.Errorf("sync backup journal: %w", err)
					}
				}
				for _, p := range pending {
					q := tx.Table(opts.table).Where(opts.idColumn+" = ?", p.id)
					for col, old := range p.old {
						if old.Valid {
							q = q.Where(col+" = ?", old.String)
						} else {
							q = q.Where(col + " IS NULL")
						}
					}
					values := make(map[string]any, len(p.values))
					for col, val := range p.values {
						values[col] = val
					}
					res := q.Updates(values)
					if res.Error != nil {
						return fmt.Errorf("row %s: update: %w", p.id, res.Error)
					}
					if res.RowsAffected != 1 {
						return fmt.Errorf("row %s: concurrent modification (matched %d rows)", p.id, res.RowsAffected)
					}
				}
				return nil
			})
			if txErr != nil {
				if backupFile != nil && backupOffset >= 0 {
					if truncErr := truncateReencryptJournal(backupFile, backupOffset); truncErr != nil {
						txErr = errors.Join(txErr, fmt.Errorf("truncate backup journal after rollback: %w", truncErr))
					}
				}
				totalFailures++
				_ = reporter.failure("", "", txErr)
				fmt.Fprintf(reporter.out, "%s batch=%d scanned=%d rows=%d columns=%d skipped=%d failures=%d\n",
					mode, batchNo, scanned, batchRows, batchCols, batchSkipped, 1)
				fmt.Fprintf(reporter.out, "%s summary scanned=%d updated_rows=%d updated_columns=%d skipped=%d failures=%d\n",
					mode, totalScanned+scanned, totalRows, totalCols, totalSkipped+batchSkipped, totalFailures)
				return fmt.Errorf("crypt:reencrypt: batch %d rolled back: %w", batchNo, txErr)
			}
		}
		totalScanned += scanned
		totalRows += batchRows
		totalCols += batchCols
		totalSkipped += batchSkipped
		fmt.Fprintf(reporter.out, "%s batch=%d scanned=%d rows=%d columns=%d skipped=%d failures=%d\n",
			mode, batchNo, scanned, batchRows, batchCols, batchSkipped, 0)
		offset += len(batch)
		if len(batch) < opts.batchSize {
			break
		}
	}
	fmt.Fprintf(reporter.out, "%s summary scanned=%d updated_rows=%d updated_columns=%d skipped=%d failures=%d\n",
		mode, totalScanned, totalRows, totalCols, totalSkipped, totalFailures)
	return nil
}

func runReencryptRollback(ctx context.Context, out io.Writer, db *gorm.DB, opts reencryptOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db == nil {
		return errors.New("crypt:reencrypt: database unavailable")
	}
	if opts.batchSize <= 0 {
		return fmt.Errorf("crypt:reencrypt: batch-size must be > 0, got %d", opts.batchSize)
	}
	if err := guardReencryptProduction(opts); err != nil {
		return err
	}
	f, err := os.Open(opts.rollbackFile)
	if err != nil {
		return fmt.Errorf("crypt:reencrypt: open rollback file: %w", err)
	}
	defer f.Close()
	var entries []reencryptJournalEntry
	journalTable, journalIDColumn := "", ""
	seenEntries := make(map[string]int)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var entry reencryptJournalEntry
		if err := json.Unmarshal([]byte(text), &entry); err != nil {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: %w", line, err)
		}
		if entry.Version != 1 || !reencryptTableIdent.MatchString(entry.Table) ||
			!reencryptColumnIdent.MatchString(entry.IDColumn) || entry.ID == "" ||
			len(entry.Old) == 0 || len(entry.New) == 0 {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: malformed journal entry", line)
		}
		for col := range entry.Old {
			if !reencryptColumnIdent.MatchString(col) {
				return fmt.Errorf("crypt:reencrypt: rollback line %d: invalid column %q", line, col)
			}
		}
		for col := range entry.New {
			if !reencryptColumnIdent.MatchString(col) {
				return fmt.Errorf("crypt:reencrypt: rollback line %d: invalid column %q", line, col)
			}
		}
		if journalTable == "" {
			journalTable, journalIDColumn = entry.Table, entry.IDColumn
		} else if entry.Table != journalTable || entry.IDColumn != journalIDColumn {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: table/id_column mismatch (%s.%s, expected %s.%s)",
				line, entry.Table, entry.IDColumn, journalTable, journalIDColumn)
		}
		if len(entry.Old) != len(entry.New) {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: old/new column field mismatch", line)
		}
		for col := range entry.Old {
			if _, ok := entry.New[col]; !ok {
				return fmt.Errorf("crypt:reencrypt: rollback line %d: column %q missing from new fields", line, col)
			}
		}
		for col := range entry.New {
			if _, ok := entry.Old[col]; !ok {
				return fmt.Errorf("crypt:reencrypt: rollback line %d: column %q missing from old fields", line, col)
			}
		}
		canonical, err := json.Marshal(struct {
			Old map[string]string `json:"old"`
			New map[string]string `json:"new"`
		}{Old: entry.Old, New: entry.New})
		if err != nil {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: canonicalize entry: %w", line, err)
		}
		fingerprint := entry.Table + "\x00" + entry.IDColumn + "\x00" + entry.ID + "\x00" + string(canonical)
		if firstLine, exists := seenEntries[fingerprint]; exists {
			return fmt.Errorf("crypt:reencrypt: rollback line %d: duplicate journal entry (first seen line %d)", line, firstLine)
		}
		seenEntries[fingerprint] = line
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("crypt:reencrypt: read rollback file: %w", err)
	}
	if len(entries) == 0 {
		return errors.New("crypt:reencrypt: rollback file contains no entries")
	}
	if out == nil {
		out = io.Discard
	}
	reporter, err := newReencryptReporter(out, "rollback", opts.errorFile)
	if err != nil {
		return err
	}
	defer reporter.Close()
	reporter.table = entries[0].Table

	mode := "rollback"
	if opts.dryRun {
		mode = "rollback-dry-run"
	}
	restored, skipped, failures := 0, 0, 0
	fail := func(entry reencryptJournalEntry, msg string, cause error) error {
		failures++
		wrapped := fmt.Errorf("row %s: %s", entry.ID, msg)
		if cause != nil {
			wrapped = fmt.Errorf("row %s: %s: %w", entry.ID, msg, cause)
		}
		_ = reporter.failure(entry.ID, "", wrapped)
		return wrapped
	}

	// Reverse journal order so a row updated in multiple runs is undone in
	// reverse chronological order.
	for start := len(entries) - 1; start >= 0; {
		end := start - opts.batchSize + 1
		if end < 0 {
			end = 0
		}
		batch := make([]reencryptJournalEntry, 0, start-end+1)
		for i := start; i >= end; i-- {
			batch = append(batch, entries[i])
		}
		batchRestored, batchSkipped := 0, 0
		var failedEntry reencryptJournalEntry
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, entry := range batch {
				cols := make([]string, 0, len(entry.New))
				for col := range entry.New {
					cols = append(cols, col)
				}
				// Deterministic select order.
				sortStrings(cols)
				rows, err := tx.Table(entry.Table).
					Select(strings.Join(append([]string{entry.IDColumn}, cols...), ", ")).
					Where(entry.IDColumn+" = ?", entry.ID).
					Limit(1).
					Rows()
				if err != nil {
					return err
				}
				current := make(map[string]sql.NullString, len(cols))
				found := false
				for rows.Next() {
					dest := make([]sql.NullString, len(cols)+1)
					ptrs := make([]any, len(dest))
					for i := range dest {
						ptrs[i] = &dest[i]
					}
					if err := rows.Scan(ptrs...); err != nil {
						_ = rows.Close()
						return err
					}
					found = true
					for i, col := range cols {
						current[col] = dest[i+1]
					}
				}
				rerr := rows.Err()
				_ = rows.Close()
				if rerr != nil {
					return rerr
				}
				if !found {
					failedEntry = entry
					return fail(entry, "row not found", nil)
				}
				matchesNew, matchesOld := true, true
				for _, col := range cols {
					cell := current[col]
					if !cell.Valid || cell.String != entry.New[col] {
						matchesNew = false
					}
					if !cell.Valid || cell.String != entry.Old[col] {
						matchesOld = false
					}
				}
				if matchesOld && !matchesNew {
					batchSkipped++
					continue
				}
				if !matchesNew {
					failedEntry = entry
					return fail(entry, "concurrent modification: current value matches neither old nor new journal value", nil)
				}
				if opts.dryRun {
					batchRestored++
					continue
				}
				q := tx.Table(entry.Table).Where(entry.IDColumn+" = ?", entry.ID)
				for _, col := range cols {
					q = q.Where(col+" = ?", entry.New[col])
				}
				oldValues := make(map[string]any, len(entry.Old))
				for col, val := range entry.Old {
					oldValues[col] = val
				}
				res := q.Updates(oldValues)
				if res.Error != nil {
					failedEntry = entry
					return fail(entry, "update failed", res.Error)
				}
				if res.RowsAffected != 1 {
					failedEntry = entry
					return fail(entry, "concurrent modification during rollback", nil)
				}
				batchRestored++
			}
			return nil
		})
		if err != nil {
			if failedEntry.ID == "" {
				failedEntry = batch[0]
			}
			fmt.Fprintf(out, "%s summary restored_rows=%d skipped=%d failures=%d\n", mode, restored, skipped+batchSkipped, failures)
			return fmt.Errorf("crypt:reencrypt: rollback batch rolled back: %w", err)
		}
		restored += batchRestored
		skipped += batchSkipped
		fmt.Fprintf(out, "%s batch restored_rows=%d skipped=%d\n", mode, batchRestored, batchSkipped)
		start = end - 1
	}
	fmt.Fprintf(out, "%s summary restored_rows=%d skipped=%d failures=%d\n", mode, restored, skipped, failures)
	return nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
