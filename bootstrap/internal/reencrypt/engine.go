package reencrypt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gorm.io/gorm"

	"github.com/yekern/axon/crypt"
)

type reencryptRow struct {
	id   string
	cols []sql.NullString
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

type reencryptBatchResult struct {
	pending     []reencryptPending
	scanned     int
	rows        int
	cols        int
	skipped     int
	firstErr    error
	firstID     string
	firstColumn string
}

func buildReencryptPending(batch []reencryptRow, opts reencryptOptions, cipher *crypt.Cipher) reencryptBatchResult {
	result := reencryptBatchResult{scanned: len(batch)}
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
				result.firstErr = fmt.Errorf("row %s column %s: parse ciphertext: %w", row.id, col, err)
				result.firstID, result.firstColumn = row.id, col
				break
			}
			if !needed {
				result.skipped++
				continue
			}
			plain, err := cipher.Decrypt(old)
			if err != nil {
				result.firstErr = fmt.Errorf("row %s column %s: decrypt: %w", row.id, col, err)
				result.firstID, result.firstColumn = row.id, col
				break
			}
			enc, err := cipher.Encrypt(plain)
			if err != nil {
				result.firstErr = fmt.Errorf("row %s column %s: encrypt: %w", row.id, col, err)
				result.firstID, result.firstColumn = row.id, col
				break
			}
			p.old[col] = cell
			p.values[col] = enc
		}
		if result.firstErr != nil {
			break
		}
		if len(p.values) > 0 {
			result.pending = append(result.pending, p)
			result.rows++
			result.cols += len(p.values)
		}
	}
	return result
}

type reencryptRunState struct {
	reporter     *reencryptReporter
	backupFile   *os.File
	tailRepaired bool
}

func (s *reencryptRunState) close() {
	if s == nil {
		return
	}
	if s.backupFile != nil {
		_ = s.backupFile.Close()
	}
	if s.reporter != nil {
		_ = s.reporter.Close()
	}
}

func prepareReencryptRun(out io.Writer, db *gorm.DB, cipher *crypt.Cipher, opts reencryptOptions) (reencryptOptions, *reencryptRunState, error) {
	if db == nil {
		return opts, nil, errors.New("crypt:reencrypt: database unavailable")
	}
	if cipher == nil {
		return opts, nil, errors.New("crypt:reencrypt: cipher unavailable")
	}
	opts.columns = normalizeColumns(opts.columns)
	if err := validateReencryptOptions(opts); err != nil {
		return opts, nil, err
	}
	if err := guardReencryptProduction(opts); err != nil {
		return opts, nil, err
	}
	reporter, err := newReencryptReporter(out, opts.table, opts.errorFile)
	if err != nil {
		return opts, nil, err
	}
	state := &reencryptRunState{reporter: reporter}
	if strings.TrimSpace(opts.backupFile) != "" && !opts.dryRun {
		backupFile, err := os.OpenFile(opts.backupFile, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
		if err != nil {
			state.close()
			return opts, nil, fmt.Errorf("crypt:reencrypt: open backup file: %w", err)
		}
		state.backupFile = backupFile
		repaired, err := repairReencryptJournalTail(backupFile)
		if err != nil {
			state.close()
			return opts, nil, fmt.Errorf("crypt:reencrypt: repair backup journal: %w", err)
		}
		state.tailRepaired = repaired
	}
	return opts, state, nil
}

func runReencrypt(ctx context.Context, out io.Writer, db *gorm.DB, cipher *crypt.Cipher, opts reencryptOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	opts, state, err := prepareReencryptRun(out, db, cipher, opts)
	if err != nil {
		return err
	}
	defer state.close()
	reporter := state.reporter

	mode := "reencrypt"
	if opts.dryRun {
		mode = "dry-run"
	}
	if state.tailRepaired {
		fmt.Fprintf(reporter.out, "%s warning=repaired_incomplete_trailing_backup_journal\n", mode)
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
		result := buildReencryptPending(batch, opts, cipher)
		if result.firstErr != nil {
			totalFailures++
			reportReencryptFailure(reporter, mode, batchNo, result, totalScanned, totalRows, totalCols, totalSkipped, totalFailures, result.firstID, result.firstColumn, result.firstErr)
			return fmt.Errorf("crypt:reencrypt: batch %d rolled back: %w", batchNo, result.firstErr)
		}
		if !opts.dryRun && len(result.pending) > 0 {
			if txErr := applyReencryptBatch(ctx, db, opts, state.backupFile, result.pending); txErr != nil {
				totalFailures++
				reportReencryptFailure(reporter, mode, batchNo, result, totalScanned, totalRows, totalCols, totalSkipped, totalFailures, "", "", txErr)
				return fmt.Errorf("crypt:reencrypt: batch %d rolled back: %w", batchNo, txErr)
			}
		}
		totalScanned += result.scanned
		totalRows += result.rows
		totalCols += result.cols
		totalSkipped += result.skipped
		fmt.Fprintf(reporter.out, "%s batch=%d scanned=%d rows=%d columns=%d skipped=%d failures=%d\n",
			mode, batchNo, result.scanned, result.rows, result.cols, result.skipped, 0)
		offset += len(batch)
		if len(batch) < opts.batchSize {
			break
		}
	}
	fmt.Fprintf(reporter.out, "%s summary scanned=%d updated_rows=%d updated_columns=%d skipped=%d failures=%d\n",
		mode, totalScanned, totalRows, totalCols, totalSkipped, totalFailures)
	return nil
}

func reportReencryptFailure(reporter *reencryptReporter, mode string, batchNo int, result reencryptBatchResult, totalScanned, totalRows, totalCols, totalSkipped, totalFailures int, id, column string, cause error) {
	_ = reporter.failure(id, column, cause)
	fmt.Fprintf(reporter.out, "%s batch=%d scanned=%d rows=%d columns=%d skipped=%d failures=%d\n",
		mode, batchNo, result.scanned, result.rows, result.cols, result.skipped, 1)
	fmt.Fprintf(reporter.out, "%s summary scanned=%d updated_rows=%d updated_columns=%d skipped=%d failures=%d\n",
		mode, totalScanned+result.scanned, totalRows, totalCols, totalSkipped+result.skipped, totalFailures)
}

func applyReencryptBatch(ctx context.Context, db *gorm.DB, opts reencryptOptions, backupFile *os.File, pending []reencryptPending) error {
	backupOffset := int64(-1)
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if backupFile != nil {
			offset, err := writeBackupJournalBatch(backupFile, opts, pending)
			backupOffset = offset
			if err != nil {
				return err
			}
		}
		return updateReencryptRows(tx, opts, pending)
	})
	if txErr != nil && backupFile != nil && backupOffset >= 0 {
		if truncErr := truncateReencryptJournal(backupFile, backupOffset); truncErr != nil {
			txErr = errors.Join(txErr, fmt.Errorf("truncate backup journal after rollback: %w", truncErr))
		}
	}
	return txErr
}

func writeBackupJournalBatch(backupFile *os.File, opts reencryptOptions, pending []reencryptPending) (int64, error) {
	info, err := backupFile.Stat()
	if err != nil {
		return -1, fmt.Errorf("stat backup journal: %w", err)
	}
	offset := info.Size()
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
		return offset, fmt.Errorf("encode backup journal: %w", err)
	}
	// The journal batch is written and fsynced before the DB transaction
	// commits. A crash after commit therefore never loses rollback records; a
	// transaction failure after the write truncates the journal back to its
	// prior offset.
	if err := reencryptJournalWrite(backupFile, data); err != nil {
		return offset, fmt.Errorf("write backup journal: %w", err)
	}
	if err := reencryptJournalSync(backupFile); err != nil {
		return offset, fmt.Errorf("sync backup journal: %w", err)
	}
	return offset, nil
}

func updateReencryptRows(tx *gorm.DB, opts reencryptOptions, pending []reencryptPending) error {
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
}
