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
