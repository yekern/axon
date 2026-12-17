package reencrypt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"gorm.io/gorm"

	"github.com/yekern/axon/crypt"
)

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
