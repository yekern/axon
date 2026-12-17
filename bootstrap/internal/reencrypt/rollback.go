package reencrypt

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gorm.io/gorm"
)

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
	entries, err := readRollbackJournal(opts.rollbackFile, out)
	if err != nil {
		return err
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
		batchRestored, batchSkipped, err := rollbackBatch(ctx, db, opts, batch, fail)
		if err != nil {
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

func rollbackBatch(ctx context.Context, db *gorm.DB, opts reencryptOptions, batch []reencryptJournalEntry, fail func(reencryptJournalEntry, string, error) error) (restored, skipped int, err error) {
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, entry := range batch {
			restoredOne, skippedOne, err := rollbackEntry(tx, entry, opts, fail)
			if err != nil {
				return err
			}
			if restoredOne {
				restored++
			}
			if skippedOne {
				skipped++
			}
		}
		return nil
	})
	return restored, skipped, err
}

func rollbackEntry(tx *gorm.DB, entry reencryptJournalEntry, opts reencryptOptions, fail func(reencryptJournalEntry, string, error) error) (restored, skipped bool, err error) {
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
		return false, false, err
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
			return false, false, err
		}
		found = true
		for i, col := range cols {
			current[col] = dest[i+1]
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return false, false, rerr
	}
	if !found {
		return false, false, fail(entry, "row not found", nil)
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
		return false, true, nil
	}
	if !matchesNew {
		return false, false, fail(entry, "concurrent modification: current value matches neither old nor new journal value", nil)
	}
	if opts.dryRun {
		return true, false, nil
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
		return false, false, fail(entry, "update failed", res.Error)
	}
	if res.RowsAffected != 1 {
		return false, false, fail(entry, "concurrent modification during rollback", nil)
	}
	return true, false, nil
}

func readRollbackJournal(path string, out io.Writer) ([]reencryptJournalEntry, error) {
	if out == nil {
		out = io.Discard
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("crypt:reencrypt: open rollback file: %w", err)
	}
	defer f.Close()
	var entries []reencryptJournalEntry
	journalTable, journalIDColumn := "", ""
	seenEntries := make(map[string]int)
	reader := bufio.NewReaderSize(f, 64*1024)
	line := 0
	ignoredTrailing := 0
	for {
		raw, readErr := reader.ReadString('\n')
		if len(raw) == 0 && readErr == io.EOF {
			break
		}
		line++
		terminated := strings.HasSuffix(raw, "\n")
		text := strings.TrimSpace(raw)
		if text == "" {
			if readErr != nil && readErr != io.EOF {
				return nil, fmt.Errorf("crypt:reencrypt: read rollback file: %w", readErr)
			}
			if readErr == io.EOF {
				break
			}
			continue
		}
		if readErr != nil && readErr != io.EOF {
			return nil, fmt.Errorf("crypt:reencrypt: read rollback file: %w", readErr)
		}
		var entry reencryptJournalEntry
		if err := json.Unmarshal([]byte(text), &entry); err != nil {
			if !terminated && readErr == io.EOF {
				ignoredTrailing = line
				break
			}
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: %w", line, err)
		}
		if entry.Version != 1 || !reencryptTableIdent.MatchString(entry.Table) ||
			!reencryptColumnIdent.MatchString(entry.IDColumn) || entry.ID == "" ||
			len(entry.Old) == 0 || len(entry.New) == 0 {
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: malformed journal entry", line)
		}
		for col := range entry.Old {
			if !reencryptColumnIdent.MatchString(col) {
				return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: invalid column %q", line, col)
			}
		}
		for col := range entry.New {
			if !reencryptColumnIdent.MatchString(col) {
				return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: invalid column %q", line, col)
			}
		}
		if journalTable == "" {
			journalTable, journalIDColumn = entry.Table, entry.IDColumn
		} else if entry.Table != journalTable || entry.IDColumn != journalIDColumn {
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: table/id_column mismatch (%s.%s, expected %s.%s)",
				line, entry.Table, entry.IDColumn, journalTable, journalIDColumn)
		}
		if len(entry.Old) != len(entry.New) {
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: old/new column field mismatch", line)
		}
		for col := range entry.Old {
			if _, ok := entry.New[col]; !ok {
				return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: column %q missing from new fields", line, col)
			}
		}
		for col := range entry.New {
			if _, ok := entry.Old[col]; !ok {
				return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: column %q missing from old fields", line, col)
			}
		}
		canonical, err := json.Marshal(struct {
			Old map[string]string `json:"old"`
			New map[string]string `json:"new"`
		}{Old: entry.Old, New: entry.New})
		if err != nil {
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: canonicalize entry: %w", line, err)
		}
		fingerprint := entry.Table + "\x00" + entry.IDColumn + "\x00" + entry.ID + "\x00" + string(canonical)
		if firstLine, exists := seenEntries[fingerprint]; exists {
			return nil, fmt.Errorf("crypt:reencrypt: rollback line %d: duplicate journal entry (first seen line %d)", line, firstLine)
		}
		seenEntries[fingerprint] = line
		entries = append(entries, entry)
		if readErr == io.EOF {
			break
		}
	}
	if ignoredTrailing > 0 {
		fmt.Fprintf(out, "rollback warning: ignored incomplete trailing journal line %d\n", ignoredTrailing)
	}
	if len(entries) == 0 {
		return nil, errors.New("crypt:reencrypt: rollback file contains no entries")
	}
	return entries, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
