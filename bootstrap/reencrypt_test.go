package bootstrap

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/yekern/axon/crypt"
)

func reencryptTestKey(t *testing.T, b byte) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

func openReencryptTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "reencrypt.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.Exec("CREATE TABLE secrets (id INTEGER PRIMARY KEY, secret TEXT, other TEXT)").Error; err != nil {
		t.Fatalf("create table: %v", err)
	}
	return db
}

func legacyV1(t *testing.T, c *crypt.Cipher, plain string) string {
	t.Helper()
	raw, err := c.EncryptBytes([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	return "v1:" + base64.StdEncoding.EncodeToString(raw)
}

func TestReencryptDryRunIdempotentRollback(t *testing.T) {
	db := openReencryptTestDB(t)
	c1, err := crypt.NewCipher(reencryptTestKey(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := crypt.NewCipherKeyring(reencryptTestKey(t, 2), reencryptTestKey(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	oldCT, _ := c1.Encrypt("old-v3")
	currentCT, _ := c2.Encrypt("already-current")
	legacy := legacyV1(t, c1, "legacy-v1")
	insert := func(id int, secret any, other string) {
		t.Helper()
		if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (?, ?, ?)", id, secret, other).Error; err != nil {
			t.Fatal(err)
		}
	}
	insert(1, oldCT, "keep-1")
	insert(2, currentCT, "keep-2")
	insert(3, legacy, "keep-3")
	insert(4, nil, "keep-4")

	dir := t.TempDir()
	backup := filepath.Join(dir, "backup.jsonl")
	opts := reencryptOptions{
		table: "secrets", columns: []string{"secret"}, idColumn: "id",
		batchSize: 1, backupFile: backup,
	}

	// Dry-run validates without changing rows or creating a backup journal.
	dry := opts
	dry.dryRun = true
	var out bytes.Buffer
	if err := runReencrypt(context.Background(), &out, db, c2, dry); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "dry-run summary") || !strings.Contains(out.String(), "updated_rows=2") {
		t.Fatalf("dry-run output = %q", out.String())
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("dry-run created backup file: %v", err)
	}
	var row1 string
	db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&row1)
	if row1 != oldCT {
		t.Fatal("dry-run modified row 1")
	}

	// Actual run updates old/legacy rows and skips current/NULL rows.
	out.Reset()
	if err := runReencrypt(context.Background(), &out, db, c2, opts); err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	if !strings.Contains(out.String(), "updated_rows=2") || !strings.Contains(out.String(), "skipped=1") {
		t.Fatalf("reencrypt output = %q", out.String())
	}
	var got1, got2, got3 string
	var got4 sql.NullString
	db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got1)
	db.Raw("SELECT secret FROM secrets WHERE id = 2").Scan(&got2)
	db.Raw("SELECT secret FROM secrets WHERE id = 3").Scan(&got3)
	db.Raw("SELECT secret FROM secrets WHERE id = 4").Scan(&got4)
	if !strings.HasPrefix(got1, "v3:"+c2.KeyID()+":") || !strings.HasPrefix(got3, "v3:"+c2.KeyID()+":") {
		t.Fatalf("rows not re-encrypted with current key id: row1=%q row3=%q", got1, got3)
	}
	if got2 != currentCT || got4.Valid {
		t.Fatalf("current/NULL rows changed: row2=%q row4=%+v", got2, got4)
	}
	raw1, _ := os.ReadFile(backup)
	backupLines := len(strings.Split(strings.TrimSpace(string(raw1)), "\n"))
	if backupLines != 2 {
		t.Fatalf("backup journal lines = %d, want 2 (%q)", backupLines, raw1)
	}

	// Re-running is idempotent and does not append backup entries.
	out.Reset()
	if err := runReencrypt(context.Background(), &out, db, c2, opts); err != nil {
		t.Fatalf("second reencrypt: %v", err)
	}
	if !strings.Contains(out.String(), "updated_rows=0") || !strings.Contains(out.String(), "skipped=3") {
		t.Fatalf("second reencrypt output = %q", out.String())
	}
	raw2, _ := os.ReadFile(backup)
	if string(raw2) != string(raw1) {
		t.Fatal("idempotent rerun appended backup journal entries")
	}

	// Rollback restores both old/legacy ciphertexts and is itself idempotent.
	out.Reset()
	if err := runReencryptRollback(context.Background(), &out, db, reencryptOptions{
		rollbackFile: backup, batchSize: 1,
	}); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if !strings.Contains(out.String(), "restored_rows=2") {
		t.Fatalf("rollback output = %q", out.String())
	}
	var rb1, rb3 string
	db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&rb1)
	db.Raw("SELECT secret FROM secrets WHERE id = 3").Scan(&rb3)
	if rb1 != oldCT || rb3 != legacy {
		t.Fatalf("rollback mismatch: row1=%q row3=%q", rb1, rb3)
	}
	out.Reset()
	if err := runReencryptRollback(context.Background(), &out, db, reencryptOptions{
		rollbackFile: backup, batchSize: 1,
	}); err != nil {
		t.Fatalf("second rollback: %v", err)
	}
	if !strings.Contains(out.String(), "restored_rows=0") || !strings.Contains(out.String(), "skipped=2") {
		t.Fatalf("second rollback output = %q", out.String())
	}
}

func TestReencryptFailureRecoversAndResumes(t *testing.T) {
	db := openReencryptTestDB(t)
	c1, _ := crypt.NewCipher(reencryptTestKey(t, 1))
	c2, _ := crypt.NewCipherKeyring(reencryptTestKey(t, 2), reencryptTestKey(t, 1))
	good, _ := c1.Encrypt("good")
	corrupt := "v3:deadbeefdeadbeef:AAAA"
	if err := db.Exec("INSERT INTO secrets(id, secret, other) VALUES (1, ?, 'a'), (2, ?, 'b')", good, corrupt).Error; err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	backup := filepath.Join(dir, "backup.jsonl")
	errFile := filepath.Join(dir, "errors.jsonl")
	opts := reencryptOptions{
		table: "secrets", columns: []string{"secret"}, idColumn: "id",
		batchSize: 1, backupFile: backup, errorFile: errFile,
	}
	var out bytes.Buffer
	err := runReencrypt(context.Background(), &out, db, c2, opts)
	if err == nil || !errors.Is(err, crypt.ErrMissingKey) {
		t.Fatalf("reencrypt failure = %v, want ErrMissingKey", err)
	}
	if !strings.Contains(out.String(), "failures=1") {
		t.Fatalf("failure output = %q", out.String())
	}
	// Batch 1 committed; failing batch 2 rolled back.
	var v1, v2 string
	db.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&v1)
	db.Raw("SELECT secret FROM secrets WHERE id = 2").Scan(&v2)
	if !strings.HasPrefix(v1, "v3:"+c2.KeyID()+":") {
		t.Fatalf("first batch not committed: %q", v1)
	}
	if v2 != corrupt {
		t.Fatalf("failed batch mutated row 2: %q", v2)
	}
	errRaw, _ := os.ReadFile(errFile)
	if !strings.Contains(string(errRaw), `"id":"2"`) || !strings.Contains(string(errRaw), "decrypt") {
		t.Fatalf("error file = %q", errRaw)
	}

	// Repair row 2 and rerun: row 1 is skipped and row 2 resumes successfully.
	if err := db.Exec("UPDATE secrets SET secret = ? WHERE id = 2", good).Error; err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runReencrypt(context.Background(), &out, db, c2, opts); err != nil {
		t.Fatalf("resume reencrypt: %v", err)
	}
	if !strings.Contains(out.String(), "updated_rows=1") || !strings.Contains(out.String(), "skipped=1") {
		t.Fatalf("resume output = %q", out.String())
	}
	db.Raw("SELECT secret FROM secrets WHERE id = 2").Scan(&v2)
	if !strings.HasPrefix(v2, "v3:"+c2.KeyID()+":") {
		t.Fatalf("resumed row 2 = %q", v2)
	}
	// Backup journal has the committed row from each run (append semantics).
	raw, _ := os.ReadFile(backup)
	if got := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); got != 2 {
		t.Fatalf("backup lines after resume = %d, want 2 (%q)", got, raw)
	}
}

func TestReencryptOptionValidation(t *testing.T) {
	cases := []struct {
		name string
		opts reencryptOptions
	}{
		{"no table", reencryptOptions{columns: []string{"secret"}, idColumn: "id", batchSize: 1}},
		{"bad table", reencryptOptions{table: "bad-table", columns: []string{"secret"}, idColumn: "id", batchSize: 1}},
		{"no columns", reencryptOptions{table: "secrets", idColumn: "id", batchSize: 1}},
		{"bad column", reencryptOptions{table: "secrets", columns: []string{"bad-col"}, idColumn: "id", batchSize: 1}},
		{"duplicate column", reencryptOptions{table: "secrets", columns: []string{"secret", "secret"}, idColumn: "id", batchSize: 1}},
		{"id as column", reencryptOptions{table: "secrets", columns: []string{"id"}, idColumn: "id", batchSize: 1}},
		{"bad id column", reencryptOptions{table: "secrets", columns: []string{"secret"}, idColumn: "bad-id", batchSize: 1}},
		{"bad batch", reencryptOptions{table: "secrets", columns: []string{"secret"}, idColumn: "id", batchSize: 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateReencryptOptions(tc.opts); err == nil {
				t.Fatalf("%s should fail validation", tc.name)
			}
		})
	}
	if err := validateReencryptOptions(reencryptOptions{
		table: "schema.secrets", columns: []string{"secret"}, idColumn: "id", batchSize: 10,
	}); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
}

func TestReencryptCommandEndToEnd(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	dbPath := filepath.Join(dir, "app.db")
	oldKey := reencryptTestKey(t, 1)
	newKey := reencryptTestKey(t, 2)
	toml := fmt.Sprintf(`[app]
name = "reencrypt-test"
env = "local"
key = %q
previous_keys = [%q]
timezone = "UTC"

[database]
default = "main"
[database.connections.main]
driver = "sqlite"
database = %q

[cache]
driver = "memory"
`, newKey, oldKey, dbPath)
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE secrets (id INTEGER PRIMARY KEY, secret TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	c1, _ := crypt.NewCipher(oldKey)
	oldCT, _ := c1.Encrypt("cli-old")
	if err := db.Exec("INSERT INTO secrets(id, secret) VALUES (1, ?)", oldCT).Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	root, err := NewRootCommand(Options{Name: "axon", Version: "0.0.0", ConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--config", cfgPath, "crypt:reencrypt", "--table", "secrets", "--column", "secret", "--dry-run"})
	if err := root.Execute(); err != nil {
		t.Fatalf("cli dry-run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "dry-run summary") {
		t.Fatalf("cli dry-run output = %q", out.String())
	}
	root2, err := NewRootCommand(Options{Name: "axon", Version: "0.0.0", ConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	root2.SetOut(&out)
	root2.SetErr(&out)
	root2.SetArgs([]string{"--config", cfgPath, "crypt:reencrypt", "--table", "secrets", "--column", "secret"})
	if err := root2.Execute(); err != nil {
		t.Fatalf("cli reencrypt: %v\n%s", err, out.String())
	}
	db2, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db2.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	c2, _ := crypt.NewCipherKeyring(newKey, oldKey)
	if !strings.HasPrefix(got, "v3:"+c2.KeyID()+":") {
		t.Fatalf("cli did not reencrypt row: %q", got)
	}
}

func TestReencryptCommandRegistered(t *testing.T) {
	root, err := NewRootCommand(Options{Name: "axon", Version: "0.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	cmd, _, err := root.Find([]string{"crypt:reencrypt"})
	if err != nil || cmd == nil || cmd.Name() != "crypt:reencrypt" {
		t.Fatalf("crypt:reencrypt command missing: cmd=%v err=%v", cmd, err)
	}
	if cmd.Flags().Lookup("dry-run") == nil || cmd.Flags().Lookup("rollback-file") == nil ||
		cmd.Flags().Lookup("backup-file") == nil || cmd.Flags().Lookup("error-file") == nil {
		t.Fatal("crypt:reencrypt missing required flags")
	}
}
