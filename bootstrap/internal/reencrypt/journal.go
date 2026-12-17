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
