package crypt

import (
	"bytes"
	"sync"
	"testing"
)

func TestDecryptBytesAfterKeyRotation(t *testing.T) {
	oldKey, newKey := testKey(t), testKey(t)
	t.Setenv("AXON_APP_PREVIOUS_KEY", "")
	c1, err := NewCipher(oldKey)
	if err != nil {
		t.Fatalf("NewCipher old: %v", err)
	}
	raw, err := c1.EncryptBytes([]byte("binary secret"))
	if err != nil {
		t.Fatalf("EncryptBytes: %v", err)
	}
	t.Setenv("AXON_APP_PREVIOUS_KEY", oldKey)
	c2, err := NewCipher(newKey)
	if err != nil {
		t.Fatalf("NewCipher new: %v", err)
	}
	got, err := c2.DecryptBytes(raw)
	if err != nil {
		t.Fatalf("DecryptBytes with previous key: %v", err)
	}
	if !bytes.Equal(got, []byte("binary secret")) {
		t.Fatalf("DecryptBytes = %q", got)
	}
}

func TestDefaultCipherOwnershipAndConcurrentAccess(t *testing.T) {
	prev := Default()
	t.Cleanup(func() { SetDefault(prev) })
	c1, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	SetDefault(c1)
	if Default() != c1 {
		t.Fatal("SetDefault did not install cipher")
	}
	if CompareAndSwapDefault(c2, nil) {
		t.Fatal("CompareAndSwapDefault succeeded for wrong expected cipher")
	}
	if !CompareAndSwapDefault(c1, c2) || Default() != c2 {
		t.Fatal("CompareAndSwapDefault failed for installed cipher")
	}

	// Concurrent Value/Scan loads and default swaps must not data-race and
	// must always use a complete atomic snapshot.
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		for i := range 500 {
			if i%2 == 0 {
				SetDefault(c1)
			} else {
				SetDefault(c2)
			}
		}
	}()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 300 {
				if _, err := NewEncrypted("race-value").Value(); err != nil {
					t.Errorf("Value during default swap: %v", err)
					return
				}
				var e Encrypted
				if err := e.Scan(nil); err != nil {
					t.Errorf("Scan(nil) during default swap: %v", err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	// A stable round-trip still works after concurrent switching.
	SetDefault(c1)
	ct, err := NewEncrypted("stable").Value()
	if err != nil {
		t.Fatal(err)
	}
	var got Encrypted
	if err := got.Scan(ct); err != nil {
		t.Fatalf("Scan stable ciphertext: %v", err)
	}
	if got.String() != "stable" {
		t.Fatalf("Scan stable = %q, want stable", got.String())
	}
}

func TestRandomNegativeLength(t *testing.T) {
	c, err := NewCipher(testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Random(-1); err == nil {
		t.Fatal("Random(-1) should error")
	}
	if _, err := RandomHex(-1); err == nil {
		t.Fatal("RandomHex(-1) should error")
	}
	if _, err := c.RandomBytes(-1); err == nil {
		t.Fatal("RandomBytes(-1) should error")
	}
}
