package database_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
)

type encryptedScopeModel struct {
	ID     uint `gorm:"primaryKey"`
	Secret crypt.Encrypted
}

func testAppKey(t *testing.T, b byte) string {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestEncryptedFieldUsesDatabaseScopeCipher(t *testing.T) {
	prevDefault := crypt.Default()
	t.Cleanup(func() { crypt.SetDefault(prevDefault) })
	prevEnv := database.CurrentEnv()
	t.Cleanup(func() { database.SetEnv(prevEnv) })
	database.SetEnv("local")

	keyA, err := crypt.NewCipher(testAppKey(t, 0x11))
	if err != nil {
		t.Fatal(err)
	}
	keyB, err := crypt.NewCipher(testAppKey(t, 0x22))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the latest Application owning the compatibility default; scoped
	// DB writes still use their own Application cipher.
	crypt.SetDefault(keyB)

	dbA := openMigrateTestDB(t)
	database.ApplyScope(dbA, database.Scope{Env: "local", Location: time.UTC, Cipher: keyA})
	if err := database.AutoMigrate(dbA, &encryptedScopeModel{}); err != nil {
		t.Fatalf("migrate A: %v", err)
	}
	recA := encryptedScopeModel{Secret: crypt.NewEncrypted("alpha")}
	if err := dbA.Create(&recA).Error; err != nil {
		t.Fatalf("create A: %v", err)
	}
	var rawA struct{ Secret string }
	if err := dbA.Raw("SELECT secret FROM encrypted_scope_models WHERE id = ?", recA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA.Secret, "v3:"+keyA.KeyID()+":") {
		t.Fatalf("A ciphertext key = %q, want key id %s", rawA.Secret, keyA.KeyID())
	}

	dbB := openMigrateTestDB(t)
	database.ApplyScope(dbB, database.Scope{Env: "local", Location: time.UTC, Cipher: keyB})
	if err := database.AutoMigrate(dbB, &encryptedScopeModel{}); err != nil {
		t.Fatalf("migrate B: %v", err)
	}
	recB := encryptedScopeModel{Secret: crypt.NewEncrypted("beta")}
	if err := dbB.Create(&recB).Error; err != nil {
		t.Fatalf("create B: %v", err)
	}
	var rawB struct{ Secret string }
	if err := dbB.Raw("SELECT secret FROM encrypted_scope_models WHERE id = ?", recB.ID).Scan(&rawB).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawB.Secret, "v3:"+keyB.KeyID()+":") {
		t.Fatalf("B ciphertext key = %q, want key id %s", rawB.Secret, keyB.KeyID())
	}

	// Reads resolve key ids independent of whichever App currently owns the
	// global compatibility default.
	crypt.SetDefault(keyA)
	var gotA, gotB encryptedScopeModel
	if err := dbA.First(&gotA, recA.ID).Error; err != nil || gotA.Secret.String() != "alpha" {
		t.Fatalf("read A = %q, %v", gotA.Secret.String(), err)
	}
	if err := dbB.First(&gotB, recB.ID).Error; err != nil || gotB.Secret.String() != "beta" {
		t.Fatalf("read B = %q, %v", gotB.Secret.String(), err)
	}

	// Updates on scoped connections keep using their own cipher even while the
	// global default points at the other Application.
	crypt.SetDefault(keyB)
	if err := dbA.Model(&gotA).Update("secret", crypt.NewEncrypted("alpha2")).Error; err != nil {
		t.Fatalf("update A: %v", err)
	}
	if err := dbA.Raw("SELECT secret FROM encrypted_scope_models WHERE id = ?", recA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA.Secret, "v3:"+keyA.KeyID()+":") {
		t.Fatalf("A updated ciphertext key = %q, want %s", rawA.Secret, keyA.KeyID())
	}
	if err := dbA.First(&gotA, recA.ID).Error; err != nil || gotA.Secret.String() != "alpha2" {
		t.Fatalf("read updated A = %q, %v", gotA.Secret.String(), err)
	}

	// Unscoped DB keeps legacy global crypt.Default fallback.
	legacyDB := openMigrateTestDB(t)
	if err := database.AutoMigrate(legacyDB, &encryptedScopeModel{}); err != nil {
		t.Fatalf("migrate unscoped: %v", err)
	}
	legacyRec := encryptedScopeModel{Secret: crypt.NewEncrypted("legacy")}
	if err := legacyDB.Create(&legacyRec).Error; err != nil {
		t.Fatalf("create unscoped: %v", err)
	}
	var rawLegacy struct{ Secret string }
	if err := legacyDB.Raw("SELECT secret FROM encrypted_scope_models WHERE id = ?", legacyRec.ID).Scan(&rawLegacy).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawLegacy.Secret, "v3:"+keyB.KeyID()+":") {
		t.Fatalf("unscoped ciphertext key = %q, want global default %s", rawLegacy.Secret, keyB.KeyID())
	}

	// Scoped connection without cipher and no global default fails explicitly.
	crypt.SetDefault(nil)
	noCipherDB := openMigrateTestDB(t)
	database.ApplyScope(noCipherDB, database.Scope{Env: "local", Location: time.UTC})
	if err := database.AutoMigrate(noCipherDB, &encryptedScopeModel{}); err != nil {
		t.Fatalf("migrate no-cipher model: %v", err)
	}
	err = noCipherDB.Create(&encryptedScopeModel{Secret: crypt.NewEncrypted("missing")}).Error
	if err == nil || !strings.Contains(err.Error(), "crypt: no cipher configured") {
		t.Fatalf("no-cipher create error = %v", err)
	}
}
