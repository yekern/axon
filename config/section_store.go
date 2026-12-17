package config

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type sectionTemp struct {
	value     any
	expiresAt time.Time
}

type sectionValue struct {
	value     any
	source    SectionSource
	expiresAt time.Time
	hasExpiry bool
}

type sectionSnapshot struct {
	version uint64
	base    map[string]any
	runtime map[string]any
	temp    map[string]sectionTemp
}

type sectionChange struct {
	section      string
	old          any
	new          any
	oldSource    SectionSource
	newSource    SectionSource
	newExpiresAt time.Time
	version      uint64
	at           time.Time
}

type sectionWatcher struct {
	fn     func(sectionChange)
	active atomic.Bool
}

type queuedSectionChange struct {
	change   sectionChange
	watchers []*sectionWatcher
}

type sectionStore struct {
	mu       sync.Mutex
	state    atomic.Pointer[sectionSnapshot]
	version  uint64
	base     map[string]any
	runtime  map[string]any
	temp     map[string]sectionTemp
	watchers map[string]map[uint64]*sectionWatcher
	nextID   uint64
	pending  []queuedSectionChange
	cond     *sync.Cond
	notifyOn bool
	closed   bool
	timer    *time.Timer
	now      func() time.Time
}

func newSectionStore(base map[string]any) *sectionStore {
	baseCopy := make(map[string]any, len(base))
	for k, v := range base {
		baseCopy[k] = v
	}
	s := &sectionStore{
		base:     baseCopy,
		runtime:  map[string]any{},
		temp:     map[string]sectionTemp{},
		watchers: map[string]map[uint64]*sectionWatcher{},
		now:      time.Now,
	}
	s.cond = sync.NewCond(&s.mu)
	s.state.Store(&sectionSnapshot{
		base:    baseCopy,
		runtime: map[string]any{},
		temp:    map[string]sectionTemp{},
	})
	return s
}

func (s *sectionStore) lookup(name string) (sectionValue, bool) {
	if s == nil {
		return sectionValue{}, false
	}
	st := s.state.Load()
	if st == nil {
		return sectionValue{}, false
	}
	if tv, ok := st.temp[name]; ok {
		if s.now().Before(tv.expiresAt) {
			return sectionValue{value: tv.value, source: SectionSourceTemp, expiresAt: tv.expiresAt, hasExpiry: true}, true
		}
	}
	if v, ok := st.runtime[name]; ok {
		return sectionValue{value: v, source: SectionSourceRuntime}, true
	}
	if v, ok := st.base[name]; ok {
		return sectionValue{value: v, source: SectionSourceConfig}, true
	}
	return sectionValue{}, false
}

func (s *sectionStore) set(name string, value any, temporary bool, ttl time.Duration) error {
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
		// Drop an already-expired temp entry for this section before publishing
		// the persistent override; otherwise a late timer callback would emit a
		// duplicate temp -> runtime change after the override is already active.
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

func (s *sectionStore) reset(name string) error {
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

func (s *sectionStore) watch(name string, fn func(sectionChange)) (func(), error) {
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
		go s.notifyLoop()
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

func (s *sectionStore) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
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
	s.cond.Broadcast()
}

func (s *sectionStore) notifyLoop() {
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
				invokeSectionWatcher(w.fn, item.change)
			}
		}
	}
}

func invokeSectionWatcher(fn func(sectionChange), ch sectionChange) {
	defer func() { _ = recover() }()
	fn(ch)
}

func (s *sectionStore) emitLocked(name string, oldVal sectionValue, hasOld bool, newVal sectionValue, hasNew bool, now time.Time) {
	if !sectionChanged(oldVal, hasOld, newVal, hasNew) {
		return
	}
	watchers := s.watchers[name]
	if len(watchers) == 0 {
		return
	}
	ch := sectionChange{
		section:      name,
		old:          oldVal.value,
		new:          newVal.value,
		oldSource:    oldVal.source,
		newSource:    newVal.source,
		newExpiresAt: newVal.expiresAt,
		at:           now,
	}
	if st := s.state.Load(); st != nil {
		ch.version = st.version
	}
	target := make([]*sectionWatcher, 0, len(watchers))
	for _, w := range watchers {
		target = append(target, w)
	}
	s.pending = append(s.pending, queuedSectionChange{change: ch, watchers: target})
	s.cond.Signal()
}

func (s *sectionStore) lookupLocked(name string, now time.Time) (sectionValue, bool) {
	return lookupSectionState(s.state.Load(), name, now)
}

func lookupSectionState(st *sectionSnapshot, name string, now time.Time) (sectionValue, bool) {
	if st == nil {
		return sectionValue{}, false
	}
	if tv, ok := st.temp[name]; ok {
		if now.Before(tv.expiresAt) {
			return sectionValue{value: tv.value, source: SectionSourceTemp, expiresAt: tv.expiresAt, hasExpiry: true}, true
		}
	}
	if v, ok := st.runtime[name]; ok {
		return sectionValue{value: v, source: SectionSourceRuntime}, true
	}
	if v, ok := st.base[name]; ok {
		return sectionValue{value: v, source: SectionSourceConfig}, true
	}
	return sectionValue{}, false
}

func (s *sectionStore) commitLocked() *sectionSnapshot {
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

func (s *sectionStore) armTimerLocked(now time.Time) {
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

func (s *sectionStore) onTimer() {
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
	oldVals := make(map[string]sectionValue, len(due))
	oldHas := make(map[string]bool, len(due))
	for _, name := range due {
		tv := s.temp[name]
		oldVals[name] = sectionValue{value: tv.value, source: SectionSourceTemp, expiresAt: tv.expiresAt, hasExpiry: true}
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

func sectionChanged(oldVal sectionValue, hasOld bool, newVal sectionValue, hasNew bool) bool {
	if hasOld != hasNew {
		return true
	}
	if !hasOld {
		return false
	}
	if oldVal.source != newVal.source {
		return true
	}
	if oldVal.hasExpiry != newVal.hasExpiry || !oldVal.expiresAt.Equal(newVal.expiresAt) {
		return true
	}
	return !reflect.DeepEqual(oldVal.value, newVal.value)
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
