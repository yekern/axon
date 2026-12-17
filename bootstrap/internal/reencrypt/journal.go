package reencrypt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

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
var reencryptJournalTruncate = func(f *os.File, size int64) error { return f.Truncate(size) }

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
	if err := reencryptJournalTruncate(f, size); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	return reencryptJournalSync(f)
}

// repairReencryptJournalTail makes an existing backup JSONL safe to append to
// after a crash. A trailing partial line (no terminating newline and invalid
// JSON) is truncated back to the previous newline; a complete JSON object that
// only lost its final newline is preserved by adding the newline. A complete
// line that ends with newline and is corrupted is never silently repaired.
func repairReencryptJournalTail(f *os.File) (bool, error) {
	if f == nil {
		return false, nil
	}
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	size := info.Size()
	if size == 0 {
		return false, nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], size-1); err != nil {
		return false, err
	}
	if last[0] == '\n' {
		return false, nil
	}
	start, err := lastJournalNewlineEnd(f, size)
	if err != nil {
		return false, err
	}
	tail := make([]byte, size-start)
	if _, err := f.ReadAt(tail, start); err != nil && err != io.EOF {
		return false, err
	}
	trimmed := bytes.TrimSpace(tail)
	if len(trimmed) > 0 {
		var entry reencryptJournalEntry
		if err := json.Unmarshal(trimmed, &entry); err == nil {
			if err := reencryptJournalWrite(f, []byte("\n")); err != nil {
				return false, err
			}
			if err := reencryptJournalSync(f); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	if err := truncateReencryptJournal(f, start); err != nil {
		return false, err
	}
	return true, nil
}

func lastJournalNewlineEnd(f *os.File, size int64) (int64, error) {
	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	end := size
	for end > 0 {
		start := end - chunk
		if start < 0 {
			start = 0
		}
		n := int(end - start)
		read, err := f.ReadAt(buf[:n], start)
		if err != nil && err != io.EOF {
			return 0, err
		}
		if idx := bytes.LastIndexByte(buf[:read], '\n'); idx >= 0 {
			return start + int64(idx) + 1, nil
		}
		end = start
	}
	return 0, nil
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
