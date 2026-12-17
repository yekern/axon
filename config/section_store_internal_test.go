package config

import (
	"sync"
	"testing"
	"time"
)

func TestPersistentSetPrunesExpiredTempWithoutLateTimerEvent(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	s := newSectionStore(map[string]any{"a": 1})
	s.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	events := make(chan sectionChange, 8)
	cancel, err := s.watch("a", func(ch sectionChange) { events <- ch })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	defer s.close()

	if err := s.set("a", 2, true, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.newSource != SectionSourceTemp {
			t.Fatalf("first event = %+v, want temp set", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("temp set event not delivered")
	}

	mu.Lock()
	now = now.Add(time.Second)
	mu.Unlock()
	// Persistent Set while the expired temp entry is still present locally.
	if err := s.set("a", 3, false, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.oldSource != SectionSourceConfig || ch.newSource != SectionSourceRuntime || ch.new != 3 {
			t.Fatalf("second event = %+v, want config->runtime", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("persistent set event not delivered")
	}
	// The timer callback fires later; it must not emit a stale temp->runtime event.
	select {
	case ch := <-events:
		t.Fatalf("unexpected late event: %+v", ch)
	case <-time.After(100 * time.Millisecond):
	}
}
