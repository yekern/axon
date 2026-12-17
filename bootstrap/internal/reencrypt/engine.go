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
	tailRepaired := false
	if strings.TrimSpace(opts.backupFile) != "" && !opts.dryRun {
		backupFile, err = os.OpenFile(opts.backupFile, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
		if err != nil {
			return fmt.Errorf("crypt:reencrypt: open backup file: %w", err)
		}
		defer backupFile.Close()
		tailRepaired, err = repairReencryptJournalTail(backupFile)
		if err != nil {
			return fmt.Errorf("crypt:reencrypt: repair backup journal: %w", err)
		}
	}

	mode := "reencrypt"
	if opts.dryRun {
		mode = "dry-run"
	}
	if tailRepaired {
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
