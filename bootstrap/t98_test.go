package bootstrap_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
)

func t98Key(byteValue byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{byteValue}, 32))
}

func hasCipherKeyID(id string) bool {
	for _, got := range crypt.RegisteredKeyIDs() {
		if got == id {
			return true
		}
	}
	return false
}

func TestApplicationsReleaseExclusiveCipherAndKeepSharedKeyringDecrypt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	keyA, keyB, keyC := t98Key(0xA1), t98Key(0xB2), t98Key(0xC3)
	prevDefault := crypt.Default()
	t.Cleanup(func() { crypt.SetDefault(prevDefault) })
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "t98-a", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Configure: func(cfg *config.Config) error {
			cfg.App.Key = keyA
			cfg.App.PreviousKeys = nil
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	t.Cleanup(func() { appA.Close() })
	idA := appA.Cipher().KeyID()
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "t98-b", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Configure: func(cfg *config.Config) error {
			cfg.App.Key = keyB
			cfg.App.PreviousKey = ""
			cfg.App.PreviousKeys = []string{keyA}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap B: %v", err)
	}
	t.Cleanup(func() { appB.Close() })
	idB := appB.Cipher().KeyID()
	ct, err := appA.Cipher().Encrypt("shared-secret")
	if err != nil {
		t.Fatal(err)
	}
	// Close A first: its key id disappears from A's cipher ownership but B's
	// live keyring still indexes key A for old ciphertext reads.
	appA.Close()
	if !hasCipherKeyID(idA) {
		t.Fatal("A key id disappeared while B's live keyring still references it")
	}
	var scanned crypt.Encrypted
	if err := scanned.Scan(ct); err != nil || scanned.String() != "shared-secret" {
		t.Fatalf("decrypt after A close = %q, %v", scanned.String(), err)
	}
	// Close B: both key ids must be released (no stale default cipher).
	appB.Close()
	for _, id := range []string{idA, idB} {
		if hasCipherKeyID(id) {
			t.Fatalf("key id %s leaked after all owning applications closed", id)
		}
	}
	if cur := crypt.Default(); cur == appA.Cipher() || cur == appB.Cipher() {
		t.Fatalf("default cipher still points to a closed application")
	}

	// An exclusive application cipher is removed immediately on close.
	appC, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "t98-c", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Configure: func(cfg *config.Config) error {
			cfg.App.Key = keyC
			cfg.App.PreviousKeys = nil
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap C: %v", err)
	}
	t.Cleanup(func() { appC.Close() })
	idC := appC.Cipher().KeyID()
	if !hasCipherKeyID(idC) {
		t.Fatal("C key id missing while C is alive")
	}
	appC.Close()
	if hasCipherKeyID(idC) {
		t.Fatal("exclusive C key id leaked after close")
	}
}
