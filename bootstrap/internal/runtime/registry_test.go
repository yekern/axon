package runtime

import (
	"errors"
	"testing"
	"time"

	"github.com/yekern/axon"
)

func TestActiveApplicationOwnershipAndEpoch(t *testing.T) {
	activeMu.Lock()
	oldActive := activeApp
	activeApp = nil
	activeMu.Unlock()
	t.Cleanup(func() {
		activeMu.Lock()
		activeApp = oldActive
		activeMu.Unlock()
	})

	epoch1 := ClaimGlobalEpoch()
	if !OwnsGlobalEpoch(epoch1) {
		t.Fatal("current epoch should be owned")
	}
	epoch2 := ClaimGlobalEpoch()
	if epoch1 == epoch2 || OwnsGlobalEpoch(epoch1) || !OwnsGlobalEpoch(epoch2) {
		t.Fatalf("epoch transitions failed: %d %d", epoch1, epoch2)
	}

	appA := axon.NewApplication("runtime-a", "")
	var closed int
	appA.OnClose(func() { closed++ })
	appA.RegisterProbe("probe-a", func() error { return nil })
	prev := ActivateApplication(appA)
	if prev != nil {
		t.Fatalf("unexpected previous active app: %v", prev.Name())
	}
	if CurrentActiveApplication() != appA {
		t.Fatal("activated app is not current")
	}
	if failures := RunProbes(); len(failures) != 0 {
		t.Fatalf("active probes = %v", failures)
	}
	appB := axon.NewApplication("runtime-b", "")
	prevB := ActivateApplication(appB)
	if prevB != appA {
		t.Fatalf("previous active = %v, want appA", prevB)
	}
	RestoreActiveApplication(appB, prevB)
	if CurrentActiveApplication() != appA {
		t.Fatal("restore did not return to appA")
	}
	CloseApplication(appA)
	if closed != 1 {
		t.Fatalf("close hooks = %d, want 1", closed)
	}
	if CurrentActiveApplication() != nil {
		t.Fatal("closed app remained active")
	}

	appC := axon.NewApplication("runtime-c", "")
	ActivateApplication(appC)
	appC.Close()
	if CurrentActiveApplication() != nil {
		t.Fatal("closed current active app was not filtered")
	}
}

func TestPackageShimsUseFallbackLifecycle(t *testing.T) {
	activeMu.Lock()
	oldActive := activeApp
	activeApp = nil
	activeMu.Unlock()
	oldFallback := fallbackApp
	fallbackApp = axon.NewApplication("runtime-test-fallback", "")
	t.Cleanup(func() {
		activeMu.Lock()
		activeApp = oldActive
		activeMu.Unlock()
		fallbackApp = oldFallback
	})

	closed := 0
	OnClose(func() { closed++ })
	RegisterProbe("fallback-probe", func() error { return errors.New("down") })
	failures := RunProbes()
	if err := failures["fallback-probe"]; err == nil || err.Error() != "down" {
		t.Fatalf("fallback probes = %v", failures)
	}
	RunCloseHooks()
	RunCloseHooks()
	if closed != 1 {
		t.Fatalf("fallback close hooks = %d, want 1", closed)
	}
}

func TestLockBootSerializes(t *testing.T) {
	unlock := LockBoot()
	acquired := make(chan struct{})
	go func() {
		next := LockBoot()
		close(acquired)
		next()
	}()
	select {
	case <-acquired:
		t.Fatal("second LockBoot acquired while first lock held")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("second LockBoot did not acquire after unlock")
	}
}
