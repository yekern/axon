package bootstrap_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/crypt"
)

func reencryptCLITestKey(t *testing.T, b byte) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

func TestReencryptCommandEndToEnd(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	dbPath := filepath.Join(dir, "app.db")
	oldKey := reencryptCLITestKey(t, 1)
	newKey := reencryptCLITestKey(t, 2)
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

	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: "0.0.0", ConfigPath: cfgPath})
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
	root2, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: "0.0.0", ConfigPath: cfgPath})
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
	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: "0.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	cmd, _, err := root.Find([]string{"crypt:reencrypt"})
	if err != nil || cmd == nil || cmd.Name() != "crypt:reencrypt" {
		t.Fatalf("crypt:reencrypt command missing: cmd=%v err=%v", cmd, err)
	}
	if cmd.Flags().Lookup("dry-run") == nil || cmd.Flags().Lookup("rollback-file") == nil ||
		cmd.Flags().Lookup("backup-file") == nil || cmd.Flags().Lookup("error-file") == nil ||
		cmd.Flags().Lookup("force") == nil {
		t.Fatal("crypt:reencrypt missing required flags")
	}
}

func TestReencryptProductionRequiresForce(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	dbPath := filepath.Join(dir, "app.db")
	oldKey := reencryptCLITestKey(t, 1)
	newKey := reencryptCLITestKey(t, 2)
	toml := fmt.Sprintf(`[app]
name = "reencrypt-prod"
env = "production"
key = %q
previous_keys = [%q]
timezone = "UTC"

[server]
host = "127.0.0.1"
port = 0

[cache]
driver = "memory"

[database]
default = "main"
[database.connections.main]
driver = "sqlite"
database = %q

[session]
secure = true

[cookie]
secure = true

[api_docs]
enabled = false

[sms]
driver = "aliyun"

[mail]
driver = "aliyun"

[log]
level = "error"
format = "console"
output = "stdout"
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
	cold, _ := crypt.NewCipher(oldKey)
	cnew, _ := crypt.NewCipherKeyring(newKey, oldKey)
	oldCT, _ := cold.Encrypt("prod-secret")
	if err := db.Exec("INSERT INTO secrets(id, secret) VALUES (1, ?)", oldCT).Error; err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	runCLI := func(args ...string) (string, error) {
		root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: "0.0.0", ConfigPath: cfgPath})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"--config", cfgPath}, args...))
		err = root.Execute()
		return out.String(), err
	}
	readSecret := func() string {
		db2, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		s, _ := db2.DB()
		defer s.Close()
		var got string
		if err := db2.Raw("SELECT secret FROM secrets WHERE id = 1").Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		return got
	}

	if _, err := runCLI("crypt:reencrypt", "--table", "secrets", "--column", "secret"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("production reencrypt without --force err = %v", err)
	}
	if got := readSecret(); got != oldCT {
		t.Fatalf("guarded reencrypt mutated row: %q", got)
	}
	out, err := runCLI("crypt:reencrypt", "--table", "secrets", "--column", "secret", "--dry-run")
	if err != nil || !strings.Contains(out, "dry-run summary") {
		t.Fatalf("production dry-run = %v, %q", err, out)
	}
	backup := filepath.Join(dir, "backup.jsonl")
	if _, err := runCLI("crypt:reencrypt", "--table", "secrets", "--column", "secret", "--backup-file", backup, "--force"); err != nil {
		t.Fatalf("production --force reencrypt: %v", err)
	}
	if got := readSecret(); !strings.HasPrefix(got, "v3:"+cnew.KeyID()+":") {
		t.Fatalf("production forced reencrypt row = %q", got)
	}
	if _, err := runCLI("crypt:reencrypt", "--rollback-file", backup); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("production rollback without --force err = %v", err)
	}
	if _, err := runCLI("crypt:reencrypt", "--rollback-file", backup, "--force"); err != nil {
		t.Fatalf("production forced rollback: %v", err)
	}
	if got := readSecret(); got != oldCT {
		t.Fatalf("production forced rollback row = %q", got)
	}
}
