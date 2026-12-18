package sections

import (
	"errors"
	"fmt"
	"log"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	SourceConfig  = "config"
	SourceRuntime = "runtime"
	SourceTemp    = "temp"

	storeCloseTimeout = 2 * time.Second
)

type sectionTemp struct {
	value     any
	expiresAt time.Time
}

// Value is an untyped effective section value plus source/expiry metadata.
type Value struct {
	Value     any
	Source    string
	ExpiresAt time.Time
	HasExpiry bool
}

type sectionSnapshot struct {
	version uint64
	base    map[string]any
	runtime map[string]any
	temp    map[string]sectionTemp
}

// Change is delivered asynchronously to section watchers.
type Change struct {
	Section      string
	Old          any
	New          any
	OldSource    string
	NewSource    string
	NewExpiresAt time.Time
	Version      uint64
	At           time.Time
}

type sectionWatcher struct {
	fn     func(Change)
	active atomic.Bool
}

type queuedSectionChange struct {
	change   Change
	watchers []*sectionWatcher
}

// Store holds merged config section values and runtime/temporary overrides.
type Store struct {
	mu         sync.Mutex
	state      atomic.Pointer[sectionSnapshot]
	version    uint64
	base       map[string]any
	runtime    map[string]any
	temp       map[string]sectionTemp
	watchers   map[string]map[uint64]*sectionWatcher
	nextID     uint64
	pending    []queuedSectionChange
	cond       *sync.Cond
	notifyOn   bool
	notifyDone chan struct{}
	inflight   int
	closed     bool
	timer      *time.Timer
	now        func() time.Time
	logf       func(string, ...any)
}

// NewStore initializes a section store with merged config base values.
func NewStore(base map[string]any) *Store {
	baseCopy := make(map[string]any, len(base))
	for k, v := range base {
		baseCopy[k] = v
	}
	s := &Store{
		base:     baseCopy,
		runtime:  map[string]any{},
		temp:     map[string]sectionTemp{},
		watchers: map[string]map[uint64]*sectionWatcher{},
		now:      time.Now,
		logf:     log.Printf,
	}
	s.cond = sync.NewCond(&s.mu)
	s.state.Store(&sectionSnapshot{
		base:    baseCopy,
		runtime: map[string]any{},
		temp:    map[string]sectionTemp{},
	})
	return s
}

// Lookup returns the current effective value for name.
func (s *Store) Lookup(name string) (Value, bool) {
	if s == nil {
		return Value{}, false
	}
	st := s.state.Load()
	if st == nil {
		return Value{}, false
	}
	if tv, ok := st.temp[name]; ok {
		if s.now().Before(tv.expiresAt) {
			return Value{Value: tv.value, Source: SourceTemp, ExpiresAt: tv.expiresAt, HasExpiry: true}, true
		}
	}
	if v, ok := st.runtime[name]; ok {
		return Value{Value: v, Source: SourceRuntime}, true
	}
	if v, ok := st.base[name]; ok {
		return Value{Value: v, Source: SourceConfig}, true
	}
	return Value{}, false
}

// Set installs a persistent or temporary override for name.
func (s *Store) Set(name string, value any, temporary bool, ttl time.Duration) error {
	if s == nil {
		return errors.New("config: section store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("config: section store is closed")
	}
	if _, ok := s.base[name]; !ok {
		return fmt.Errorf("config: section %q is not registered on this config", name)
	}
	now := s.now()
	oldVal, hasOld := s.lookupLocked(name, now)
	if temporary {
		newTemp := cloneSectionTempMap(s.temp)
		newTemp[name] = sectionTemp{value: value, expiresAt: now.Add(ttl)}
		s.temp = newTemp
	} else {
		if tv, ok := s.temp[name]; ok && !now.Before(tv.expiresAt) {
			newTemp := cloneSectionTempMap(s.temp)
			delete(newTemp, name)
			s.temp = newTemp
		}
		newRuntime := cloneSectionAnyMap(s.runtime)
		newRuntime[name] = value
		s.runtime = newRuntime
	}
	newState := s.commitLocked()
	s.armTimerLocked(now)
	newVal, hasNew := lookupSectionState(newState, name, now)
	s.emitLocked(name, oldVal, hasOld, newVal, hasNew, now)
	return nil
}

// Reset removes persistent and temporary overrides for name.
func (s *Store) Reset(name string) error {
	if s == nil {
		return errors.New("config: section store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("config: section store is closed")
	}
	if _, ok := s.base[name]; !ok {
		return fmt.Errorf("config: section %q is not registered on this config", name)
	}
	_, hasRuntime := s.runtime[name]
	_, hasTemp := s.temp[name]
	if !hasRuntime && !hasTemp {
		return nil
	}
	now := s.now()
	oldVal, hasOld := s.lookupLocked(name, now)
	if hasRuntime {
		newRuntime := cloneSectionAnyMap(s.runtime)
		delete(newRuntime, name)
		s.runtime = newRuntime
	}
	if hasTemp {
		newTemp := cloneSectionTempMap(s.temp)
		delete(newTemp, name)
		s.temp = newTemp
	}
	newState := s.commitLocked()
	s.armTimerLocked(now)
	newVal, hasNew := lookupSectionState(newState, name, now)
	s.emitLocked(name, oldVal, hasOld, newVal, hasNew, now)
	return nil
}

// Watch subscribes to section changes; cancel is idempotent.
func (s *Store) Watch(name string, fn func(Change)) (func(), error) {
	if s == nil {
		return nil, errors.New("config: section store is not initialized")
	}
	if fn == nil {
		return nil, errors.New("config: nil watcher")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("config: section store is closed")
	}
	if _, ok := s.base[name]; !ok {
		return nil, fmt.Errorf("config: section %q is not registered on this config", name)
	}
	w := &sectionWatcher{fn: fn}
	w.active.Store(true)
	s.nextID++
	id := s.nextID
	if s.watchers[name] == nil {
		s.watchers[name] = map[uint64]*sectionWatcher{}
	}
	s.watchers[name][id] = w
	if !s.notifyOn {
		s.notifyOn = true
		done := make(chan struct{})
		s.notifyDone = done
		go func() {
			defer close(done)
			s.notifyLoop()
		}()
	}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			w.active.Store(false)
			s.mu.Lock()
			delete(s.watchers[name], id)
			if len(s.watchers[name]) == 0 {
				delete(s.watchers, name)
			}
			s.mu.Unlock()
		})
	}
	return cancel, nil
}

// Close stops timers and watchers, prevents new watcher callbacks from
// entering, and waits up to storeCloseTimeout for the notify loop to exit.
// A blocked business watcher cannot hold Close forever; timeout is logged.
// Close is idempotent.
func (s *Store) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	for _, byID := range s.watchers {
		for _, w := range byID {
			w.active.Store(false)
		}
	}
	s.watchers = map[string]map[uint64]*sectionWatcher{}
	s.pending = nil
	done := s.notifyDone
	s.cond.Broadcast()
	s.mu.Unlock()
	if done == nil {
		return
	}
	timer := time.NewTimer(storeCloseTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.mu.Lock()
		inflight := s.inflight
		s.mu.Unlock()
		logf := s.logf
		if logf == nil {
			logf = log.Printf
		}
		logf("config: section store close timed out after %s; %d watcher callback(s) still running", storeCloseTimeout, inflight)
	}
}

func (s *Store) notifyLoop() {
	for {
		s.mu.Lock()
		for len(s.pending) == 0 && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.pending = nil
			s.mu.Unlock()
			return
		}
		batch := s.pending
		s.pending = nil
		s.mu.Unlock()
		for _, item := range batch {
			for _, w := range item.watchers {
				if !w.active.Load() {
					continue
				}
				s.mu.Lock()
				if s.closed {
					s.mu.Unlock()
					return
				}
				s.inflight++
				s.mu.Unlock()
				invokeSectionWatcher(w.fn, item.change)
				s.mu.Lock()
				s.inflight--
				s.mu.Unlock()
			}
		}
	}
}

func invokeSectionWatcher(fn func(Change), ch Change) {
	defer func() { _ = recover() }()
	fn(ch)
}

func (s *Store) emitLocked(name string, oldVal Value, hasOld bool, newVal Value, hasNew bool, now time.Time) {
	if !sectionChanged(oldVal, hasOld, newVal, hasNew) {
		return
	}
	watchers := s.watchers[name]
	if len(watchers) == 0 {
		return
	}
	ch := Change{
		Section:      name,
		Old:          oldVal.Value,
		New:          newVal.Value,
		OldSource:    oldVal.Source,
		NewSource:    newVal.Source,
		NewExpiresAt: newVal.ExpiresAt,
		At:           now,
	}
	if st := s.state.Load(); st != nil {
		ch.Version = st.version
	}
	target := make([]*sectionWatcher, 0, len(watchers))
	for _, w := range watchers {
		target = append(target, w)
	}
	s.pending = append(s.pending, queuedSectionChange{change: ch, watchers: target})
	s.cond.Signal()
}

func (s *Store) lookupLocked(name string, now time.Time) (Value, bool) {
	return lookupSectionState(s.state.Load(), name, now)
}

func lookupSectionState(st *sectionSnapshot, name string, now time.Time) (Value, bool) {
	if st == nil {
		return Value{}, false
	}
	if tv, ok := st.temp[name]; ok {
		if now.Before(tv.expiresAt) {
			return Value{Value: tv.value, Source: SourceTemp, ExpiresAt: tv.expiresAt, HasExpiry: true}, true
		}
	}
	if v, ok := st.runtime[name]; ok {
		return Value{Value: v, Source: SourceRuntime}, true
	}
	if v, ok := st.base[name]; ok {
		return Value{Value: v, Source: SourceConfig}, true
	}
	return Value{}, false
}

func (s *Store) commitLocked() *sectionSnapshot {
	s.version++
	st := &sectionSnapshot{
		version: s.version,
		base:    s.base,
		runtime: s.runtime,
		temp:    s.temp,
	}
	s.state.Store(st)
	return st
}

func (s *Store) armTimerLocked(now time.Time) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	var earliest time.Time
	found := false
	for _, tv := range s.temp {
		if !found || tv.expiresAt.Before(earliest) {
			earliest = tv.expiresAt
			found = true
		}
	}
	if !found {
		return
	}
	delay := earliest.Sub(now)
	if delay < 0 {
		delay = 0
	}
	s.timer = time.AfterFunc(delay, s.onTimer)
}

func (s *Store) onTimer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	now := s.now()
	var due []string
	for name, tv := range s.temp {
		if !now.Before(tv.expiresAt) {
			due = append(due, name)
		}
	}
	if len(due) == 0 {
		s.armTimerLocked(now)
		return
	}
	sort.Strings(due)
	oldVals := make(map[string]Value, len(due))
	oldHas := make(map[string]bool, len(due))
	for _, name := range due {
		tv := s.temp[name]
		oldVals[name] = Value{Value: tv.value, Source: SourceTemp, ExpiresAt: tv.expiresAt, HasExpiry: true}
		oldHas[name] = true
	}
	newTemp := cloneSectionTempMap(s.temp)
	for _, name := range due {
		delete(newTemp, name)
	}
	s.temp = newTemp
	newState := s.commitLocked()
	s.armTimerLocked(now)
	for _, name := range due {
		newVal, hasNew := lookupSectionState(newState, name, now)
		s.emitLocked(name, oldVals[name], oldHas[name], newVal, hasNew, now)
	}
}

func sectionChanged(oldVal Value, hasOld bool, newVal Value, hasNew bool) bool {
	if hasOld != hasNew {
		return true
	}
	if !hasOld {
		return false
	}
	if oldVal.Source != newVal.Source {
		return true
	}
	if oldVal.HasExpiry != newVal.HasExpiry || !oldVal.ExpiresAt.Equal(newVal.ExpiresAt) {
		return true
	}
	return !reflect.DeepEqual(oldVal.Value, newVal.Value)
}

func cloneSectionAnyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneSectionTempMap(m map[string]sectionTemp) map[string]sectionTemp {
	out := make(map[string]sectionTemp, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
