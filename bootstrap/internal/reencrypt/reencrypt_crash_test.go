package reencrypt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/crypt"
)

func journalTestLine(t *testing.T, entry reencryptJournalEntry) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestReencryptRollbackRecoversIncompleteTrailingLine(t *testing.T) {
	db := openReencryptTestDB(t)
	c1, _ := crypt.NewCipher(reencryptTestKey(t, 0x11))
	c2, _ := crypt.NewCipherKeyring(reencryptTestKey(t, 0x22), reencryptTestKey(t, 0x11))
	oldCT, _ := c1.Encrypt("old-tail")
	newCT, _ := c2.Encrypt("old-tail")
	if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (1, ?, 'a')", newCT).Error; err != nil {
		t.Fatal(err)
	}
	entry := reencryptJournalEntry{
		Version: 1, Table: "secrets", IDColumn: "id", ID: "1",
		Old: map[string]string{"secret": oldCT},
		New: map[string]string{"secret": newCT},
	}
	line := journalTestLine(t, entry)
	journal := filepath.Join(t.TempDir(), "backup.jsonl")
	if err := os.WriteFile(journal, []byte(line+"\n{\"version\":1,\"table\":\"sec"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runReencryptRollback(context.Background(), &out, db, reencryptOptions{
		rollbackFile: journal, batchSize: 10,
	}); err != nil {
		t.Fatalf("rollback with incomplete trailing tail: %v", err)
	}
	if !strings.Contains(out.String(), "ignored incomplete trailing journal line") {
		t.Fatalf("rollback output missing trailing warning: %q", out.String())
	}
	var got struct{ Secret string }
	if err := db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Secret != oldCT {
		t.Fatalf("rollback restored secret = %q, want old %q", got.Secret, oldCT)
	}

	// Middle corruption must never be silently skipped, even if a valid line
	// follows it.
	if err := db.Exec("UPDATE secrets SET secret = ? WHERE id = 1", newCT).Error; err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, []byte(line+"\n{broken}\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runReencryptRollback(context.Background(), &bytes.Buffer{}, db, reencryptOptions{
		rollbackFile: journal, batchSize: 10,
	})
	if err == nil || !strings.Contains(err.Error(), "rollback line 2") {
		t.Fatalf("middle corruption err = %v, want rollback line 2", err)
	}
	if err := db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Secret != newCT {
		t.Fatalf("middle corruption changed secret = %q", got.Secret)
	}
}

func TestReencryptRollbackAcceptsCompleteFinalLineWithoutNewline(t *testing.T) {
	db := openReencryptTestDB(t)
	c1, _ := crypt.NewCipher(reencryptTestKey(t, 0x12))
	c2, _ := crypt.NewCipherKeyring(reencryptTestKey(t, 0x23), reencryptTestKey(t, 0x12))
	oldCT, _ := c1.Encrypt("final-line")
	newCT, _ := c2.Encrypt("final-line")
	if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (1, ?, 'a')", newCT).Error; err != nil {
		t.Fatal(err)
	}
	line := journalTestLine(t, reencryptJournalEntry{
		Version: 1, Table: "secrets", IDColumn: "id", ID: "1",
		Old: map[string]string{"secret": oldCT},
		New: map[string]string{"secret": newCT},
	})
	journal := filepath.Join(t.TempDir(), "backup.jsonl")
	if err := os.WriteFile(journal, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runReencryptRollback(context.Background(), &bytes.Buffer{}, db, reencryptOptions{
		rollbackFile: journal, batchSize: 10,
	}); err != nil {
		t.Fatalf("rollback complete final line without newline: %v", err)
	}
	var got struct{ Secret string }
	if err := db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Secret != oldCT {
		t.Fatalf("restored secret = %q, want %q", got.Secret, oldCT)
	}
}

func TestReencryptResumeRepairsIncompleteTailBeforeAppending(t *testing.T) {
	db := openReencryptTestDB(t)
	c2, _ := crypt.NewCipherKeyring(reencryptTestKey(t, 0x33), reencryptTestKey(t, 0x44))
	oldCT := legacyV1(t, c2, "resume-tail")
	if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (1, ?, 'a')", oldCT).Error; err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.jsonl")
	dummy := journalTestLine(t, reencryptJournalEntry{
		Version: 1, Table: "secrets", IDColumn: "id", ID: "999",
		Old: map[string]string{"secret": "dummy-old"},
		New: map[string]string{"secret": "dummy-new"},
	})
	if err := os.WriteFile(backup, []byte(dummy+"\n{\"version\":1,\"table\":\"sec"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runReencrypt(context.Background(), &out, db, c2, reencryptOptions{
		table: "secrets", columns: []string{"secret"}, idColumn: "id",
		batchSize: 10, backupFile: backup,
	}); err != nil {
		t.Fatalf("resume reencrypt: %v", err)
	}
	if !strings.Contains(out.String(), "repaired_incomplete_trailing_backup_journal") {
		t.Fatalf("resume output missing repair warning: %q", out.String())
	}
	raw, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("backup lines after resume = %d, want 2: %q", len(lines), raw)
	}
	for i, line := range lines {
		var entry reencryptJournalEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("repaired backup line %d invalid JSON: %v (%q)", i+1, err, line)
		}
	}
	var second reencryptJournalEntry
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatal(err)
	}
	if second.ID != "1" || second.Old["secret"] != oldCT || !strings.HasPrefix(second.New["secret"], "v3:"+c2.KeyID()+":") {
		t.Fatalf("new journal entry = %+v", second)
	}

	// A complete final JSON object without newline is preserved (newline added)
	// before the next batch is appended.
	if err := db.Exec("UPDATE secrets SET secret = ? WHERE id = 1", legacyV1(t, c2, "resume-tail-2")).Error; err != nil {
		t.Fatal(err)
	}
	backup2 := filepath.Join(t.TempDir(), "backup2.jsonl")
	if err := os.WriteFile(backup2, []byte(dummy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runReencrypt(context.Background(), &bytes.Buffer{}, db, c2, reencryptOptions{
		table: "secrets", columns: []string{"secret"}, idColumn: "id",
		batchSize: 10, backupFile: backup2,
	}); err != nil {
		t.Fatalf("resume with complete tail: %v", err)
	}
	raw2, err := os.ReadFile(backup2)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(strings.Split(strings.TrimSpace(string(raw2)), "\n")); got != 2 {
		t.Fatalf("backup2 lines = %d, want 2: %q", got, raw2)
	}
}

func TestReencryptRepairFailureStopsBeforeChangingDatabase(t *testing.T) {
	db := openReencryptTestDB(t)
	c1, _ := crypt.NewCipher(reencryptTestKey(t, 0x55))
	c2, _ := crypt.NewCipherKeyring(reencryptTestKey(t, 0x66), reencryptTestKey(t, 0x55))
	oldCT, _ := c1.Encrypt("repair-fail")
	if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (1, ?, 'a')", oldCT).Error; err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.jsonl")
	if err := os.WriteFile(backup, []byte("{\"version\":1,\"table\":\"secrets"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := reencryptJournalTruncate
	t.Cleanup(func() { reencryptJournalTruncate = orig })
	reencryptJournalTruncate = func(*os.File, int64) error { return errors.New("simulated repair failure") }
	err := runReencrypt(context.Background(), &bytes.Buffer{}, db, c2, reencryptOptions{
		table: "secrets", columns: []string{"secret"}, idColumn: "id",
		batchSize: 10, backupFile: backup,
	})
	if err == nil || !strings.Contains(err.Error(), "simulated repair failure") {
		t.Fatalf("repair failure err = %v", err)
	}
	var got struct{ Secret string }
	if err := db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Secret != oldCT {
		t.Fatalf("repair failure changed secret = %q, want %q", got.Secret, oldCT)
	}
}
