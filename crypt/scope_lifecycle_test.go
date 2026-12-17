package crypt

import (
	"errors"
	"sync"
	"testing"
)

func hasRegisteredID(id string) bool {
	for _, got := range RegisteredKeyIDs() {
		if got == id {
			return true
		}
	}
	return false
}

func TestCipherRegistryScopeOwnershipAndRelease(t *testing.T) {
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	SetDefault(nil)

	c, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	id := c.KeyID()
	if !CipherRegistered(c) || !hasRegisteredID(id) {
		t.Fatal("NewCipher was not registered for standalone compatibility")
	}
	scope := NewScope(c)
	if CipherRefCount(c) != 1 {
		t.Fatalf("scope ref count = %d, want 1", CipherRefCount(c))
	}
	// Repeated SetDefault with the same cipher is idempotent and must not leak
	// a retain reference.
	scope.SetDefault(c)
	if CipherRefCount(c) != 1 {
		t.Fatalf("ref count after same SetDefault = %d, want 1", CipherRefCount(c))
	}
	scope.SetDefault(nil)
	if CipherRegistered(c) || hasRegisteredID(id) {
		t.Fatal("cipher remained registered after last scope reference released")
	}
	// Retain after removal re-registers the key id for old ciphertext scans.
	RetainCipher(c)
	if !CipherRegistered(c) || CipherRefCount(c) != 1 || !hasRegisteredID(id) {
		t.Fatal("cipher not re-registered by RetainCipher")
	}
	ReleaseCipher(c)
	if CipherRegistered(c) || hasRegisteredID(id) {
		t.Fatal("cipher remained registered after final ReleaseCipher")
	}
}

func TestSharedKeyIDFallsBackAcrossLiveKeyrings(t *testing.T) {
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	SetDefault(nil)

	oldKey, newKey := testKey(t), testKey(t)
	cOld, err := NewCipher(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	cNew, err := NewCipherKeyring(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := cOld.Encrypt("shared-old-key")
	if err != nil {
		t.Fatal(err)
	}
	oldID := cOld.KeyID()
	scopeOld := NewScope(cOld)
	scopeNew := NewScope(cNew)
	if CipherRefCount(cOld) != 1 || CipherRefCount(cNew) != 1 {
		t.Fatalf("refs old=%d new=%d, want 1 each", CipherRefCount(cOld), CipherRefCount(cNew))
	}
	// Releasing the old cipher removes its registry object, but the keyring in
	// the live new cipher still indexes the old key id.
	scopeOld.Close()
	if CipherRegistered(cOld) {
		t.Fatal("old cipher still registered after its scope closed")
	}
	if !hasRegisteredID(oldID) {
		t.Fatal("old key id disappeared while a live keyring still includes it")
	}
	var scanned Encrypted
	if err := scanned.Scan(ct); err != nil || scanned.String() != "shared-old-key" {
		t.Fatalf("scan old ciphertext through live keyring = %q, %v", scanned.String(), err)
	}
	scopeNew.Close()
	if hasRegisteredID(oldID) || hasRegisteredID(cNew.KeyID()) {
		t.Fatal("key ids remained registered after all scopes closed")
	}
	if err := scanned.Scan(ct); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("scan after all owners closed = %v, want ErrMissingKey", err)
	}
}

func TestCipherRegistryConcurrentRetainRelease(t *testing.T) {
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	SetDefault(nil)
	c, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	AdoptCipher(c)
	// Use a scope as the final owner while concurrent callers retain/release
	// and look up key ids; no map races or lost references are allowed.
	scope := NewScope(c)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 100 {
				RetainCipher(c)
				_ = hasRegisteredID(c.KeyID())
				ReleaseCipher(c)
			}
		}()
	}
	close(start)
	wg.Wait()
	if !CipherRegistered(c) || CipherRefCount(c) != 1 {
		t.Fatalf("after concurrent retain/release registered=%v refs=%d, want true/1", CipherRegistered(c), CipherRefCount(c))
	}
	scope.Close()
	if CipherRegistered(c) {
		t.Fatal("cipher leaked after final scope close")
	}
}
