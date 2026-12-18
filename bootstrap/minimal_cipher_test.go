package bootstrap_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/seed"
)

type minimalCipherModel struct {
	ID     uint `gorm:"primaryKey"`
	Secret crypt.Encrypted
}

func (minimalCipherModel) TableName() string { return "minimal_cipher_models" }

type minimalSeedFunc func(context.Context) error

func (f minimalSeedFunc) Run(ctx context.Context) error { return f(ctx) }

func minimalCipherKey(b byte) string {
	raw := bytes.Repeat([]byte{b}, 32)
	return base64.StdEncoding.EncodeToString(raw)
}

func writeMinimalCipherConfig(t *testing.T, dir, appKey, previousKey, dbPath string) string {
	t.Helper()
	var app strings.Builder
	app.WriteString("[app]\nname = \"minimal-cipher\"\nenv = \"local\"\n")
	if appKey != "" {
		fmt.Fprintf(&app, "key = %q\n", appKey)
	}
	if previousKey != "" {
		fmt.Fprintf(&app, "previous_keys = [%q]\n", previousKey)
	}
	redisAddr := fmt.Sprintf("127.0.0.1:%d", cliFreePort(t))
	toml := fmt.Sprintf(`%s
[database]
default = "main"

[database.connections.main]
driver = "sqlite"
database = %q

[redis]
addr = %q

[cache]
driver = "memory"

[cron]
enabled = false

[log]
level = "error"
format = "console"
output = "stdout"
`, app.String(), dbPath, redisAddr)
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func runMinimalCipherCommand(t *testing.T, cfgPath string, opts bootstrap.Options, args ...string) (string, error) {
	t.Helper()
	opts.ConfigPath = cfgPath
	if opts.Name == "" {
		opts.Name = "minimal-cipher"
	}
	if opts.Version == "" {
		opts.Version = "0.0.0"
	}
	root, err := bootstrap.NewRootCommand(opts)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func TestCLIMinimalBootInstallsCipherAndEncryptedSeedWorks(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "minimal.db")
	keyCurrent := minimalCipherKey(0x11)
	keyPrevious := minimalCipherKey(0x22)

	prevCipher, err := crypt.NewCipherKeyring(keyPrevious)
	if err != nil {
		t.Fatalf("previous cipher: %v", err)
	}
	t.Cleanup(func() { crypt.UnregisterCipher(prevCipher) })
	legacyCiphertext, err := prevCipher.Encrypt("legacy-minimal-secret")
	if err != nil {
		t.Fatalf("encrypt with previous key: %v", err)
	}

	cfgPath := writeMinimalCipherConfig(t, dir, keyCurrent, keyPrevious, dbPath)
	var captured *axon.Application
	providers := []axon.Provider{func(a *axon.Application) error {
		captured = a
		if a.Cipher() == nil {
			return errors.New("minimal provider: cipher is nil with app.key configured")
		}
		if got := len(a.Cipher().KeyIDs()); got != 2 {
			return fmt.Errorf("minimal cipher key count = %d, want 2", got)
		}
		if got, err := a.Cipher().Decrypt(legacyCiphertext); err != nil || got != "legacy-minimal-secret" {
			return fmt.Errorf("minimal cipher previous-key decrypt = %q, %v", got, err)
		}
		if err := database.AutoMigrate(a.DB(), &minimalCipherModel{}); err != nil {
			return fmt.Errorf("auto migrate minimal cipher model: %w", err)
		}
		return nil
	}}

	seederName := fmt.Sprintf("minimal-cipher-%d", time.Now().UnixNano())
	seed.Register(seederName, minimalSeedFunc(func(ctx context.Context) error {
		if captured == nil || captured.DB() == nil {
			return errors.New("seeder: minimal application/database unavailable")
		}
		db := captured.DB().WithContext(ctx)
		created := minimalCipherModel{Secret: crypt.NewEncrypted("minimal-secret")}
		if err := db.Create(&created).Error; err != nil {
			return fmt.Errorf("create encrypted model: %w", err)
		}
		var raw struct {
			Secret string
		}
		if err := db.Table("minimal_cipher_models").Select("secret").Where("id = ?", created.ID).Take(&raw).Error; err != nil {
			return fmt.Errorf("read raw ciphertext: %w", err)
		}
		if !strings.HasPrefix(raw.Secret, "v3:") || strings.Contains(raw.Secret, "minimal-secret") {
			return fmt.Errorf("raw encrypted column = %q, want v3 ciphertext", raw.Secret)
		}
		var got minimalCipherModel
		if err := db.First(&got, created.ID).Error; err != nil {
			return fmt.Errorf("read decrypted model: %w", err)
		}
		if got.Secret.String() != "minimal-secret" {
			return fmt.Errorf("decrypted value = %q, want minimal-secret", got.Secret.String())
		}
		return nil
	}))

	if _, err := runMinimalCipherCommand(t, cfgPath, bootstrap.Options{Providers: providers}, "seed", "--only", seederName); err != nil {
		t.Fatalf("minimal seed with encrypted model: %v", err)
	}
	bootedCipher := captured.Cipher()
	if bootedCipher == nil {
		t.Fatal("minimal boot cipher is nil")
	}
	if crypt.CipherRegistered(bootedCipher) {
		t.Fatal("minimal cipher remained registered after command teardown")
	}
}

func TestCLIMinimalBootUsesOptionsCipherOverKey(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "minimal-options.db")
	injected, err := crypt.NewCipherKeyring(minimalCipherKey(0x33))
	if err != nil {
		t.Fatalf("injected cipher: %v", err)
	}
	t.Cleanup(func() { crypt.UnregisterCipher(injected) })

	cfgPath := writeMinimalCipherConfig(t, dir, "not-a-valid-app-key", "", dbPath)
	var captured *axon.Application
	providers := []axon.Provider{func(a *axon.Application) error {
		captured = a
		if a.Cipher() != injected {
			return errors.New("minimal provider did not use Options.Cipher")
		}
		if err := database.AutoMigrate(a.DB(), &minimalCipherModel{}); err != nil {
			return fmt.Errorf("auto migrate: %w", err)
		}
		created := minimalCipherModel{Secret: crypt.NewEncrypted("injected-secret")}
		if err := a.DB().Create(&created).Error; err != nil {
			return fmt.Errorf("create injected encrypted model: %w", err)
		}
		var got minimalCipherModel
		if err := a.DB().First(&got, created.ID).Error; err != nil {
			return fmt.Errorf("read injected encrypted model: %w", err)
		}
		if got.Secret.String() != "injected-secret" {
			return fmt.Errorf("injected decrypted value = %q", got.Secret.String())
		}
		return nil
	}}

	out, err := runMinimalCipherCommand(t, cfgPath, bootstrap.Options{Cipher: injected, Providers: providers}, "routes:list")
	if err != nil {
		t.Fatalf("minimal routes:list with Options.Cipher: %v\n%s", err, out)
	}
	if captured == nil || captured.Cipher() != injected {
		t.Fatal("Options.Cipher was not retained by minimal application")
	}
	if crypt.CipherRegistered(injected) {
		t.Fatal("injected minimal cipher remained registered after teardown")
	}
}

func TestCLIMinimalBootRejectsInvalidAppKey(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "minimal-invalid-key.db")
	cfgPath := writeMinimalCipherConfig(t, dir, "not-valid-base64", "", dbPath)
	providerCalled := false
	providers := []axon.Provider{func(*axon.Application) error {
		providerCalled = true
		return nil
	}}
	_, err := runMinimalCipherCommand(t, cfgPath, bootstrap.Options{Providers: providers}, "routes:list")
	if err == nil {
		t.Fatal("minimal boot with invalid app.key should fail")
	}
	if !strings.Contains(err.Error(), "bootstrap: crypt:") || !strings.Contains(strings.ToLower(err.Error()), "key") {
		t.Fatalf("invalid app.key error = %v, want crypt key error", err)
	}
	if providerCalled {
		t.Fatal("provider ran despite invalid app.key")
	}
}

func TestCLIMinimalBootWithoutKeyKeepsCipherNilAndMaintenanceWorks(t *testing.T) {
	prevDefault := crypt.Default()
	crypt.SetDefault(nil)
	t.Cleanup(func() { crypt.SetDefault(prevDefault) })

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "minimal-no-key.db")
	cfgPath := writeMinimalCipherConfig(t, dir, "", "", dbPath)
	cipherNil := false
	var encryptedErr error
	providers := []axon.Provider{func(a *axon.Application) error {
		cipherNil = a.Cipher() == nil
		if err := database.AutoMigrate(a.DB(), &minimalCipherModel{}); err != nil {
			return err
		}
		encryptedErr = a.DB().Create(&minimalCipherModel{Secret: crypt.NewEncrypted("unavailable")}).Error
		return nil
	}}

	out, err := runMinimalCipherCommand(t, cfgPath, bootstrap.Options{Providers: providers}, "routes:list")
	if err != nil {
		t.Fatalf("minimal routes:list without app.key: %v\n%s", err, out)
	}
	if !cipherNil {
		t.Fatal("minimal app.Cipher() should be nil without app.key/Options.Cipher")
	}
	if encryptedErr == nil || !strings.Contains(encryptedErr.Error(), "no cipher configured") {
		t.Fatalf("encrypted write without key error = %v, want no cipher configured", encryptedErr)
	}
}
