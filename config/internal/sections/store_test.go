package sections

import (
	"sync"
	"testing"
	"time"
)

func TestPersistentSetPrunesExpiredTempWithoutLateTimerEvent(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	s := NewStore(map[string]any{"a": 1})
	s.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	events := make(chan Change, 8)
	cancel, err := s.Watch("a", func(ch Change) { events <- ch })
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	defer s.Close()

	if err := s.Set("a", 2, true, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.NewSource != SourceTemp {
			t.Fatalf("first event = %+v, want temp set", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("temp set event not delivered")
	}

	mu.Lock()
	now = now.Add(time.Second)
	mu.Unlock()
	if err := s.Set("a", 3, false, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case ch := <-events:
		if ch.OldSource != SourceConfig || ch.NewSource != SourceRuntime || ch.New != 3 {
			t.Fatalf("second event = %+v, want config->runtime", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("persistent set event not delivered")
	}
	select {
	case ch := <-events:
		t.Fatalf("unexpected late event: %+v", ch)
	case <-time.After(100 * time.Millisecond):
	}
}
