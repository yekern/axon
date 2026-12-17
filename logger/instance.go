package logger

import (
	"sync"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
)

// Instance is an independent logger sink owned by one Application. New builds
// the sink without touching the process-global compatibility logger; Install
// makes it visible to package-level helpers until RemoveInstance/close.
type Instance struct {
	state *loggerState
	mu    sync.Mutex
}

// New builds an independent logger from cfg without mutating package globals.
func New(cfg config.LogConfig) (*Instance, error) {
	st, err := buildState(cfg)
	if err != nil {
		return nil, err
	}
	return &Instance{state: st}, nil
}

// Logger returns the dedicated *zap.Logger for this instance.
func (i *Instance) Logger() *zap.Logger {
	if i == nil || i.state == nil || i.state.global == nil {
		return zap.NewNop()
	}
	return i.state.global
}

// Sync flushes and stops this instance's sink without touching other
// Applications' loggers. Safe to call multiple times.
func (i *Instance) Sync() {
	if i == nil || i.state == nil {
		return
	}
	i.mu.Lock()
	st := i.state
	i.mu.Unlock()
	if st.life != nil {
		st.life.stopNow()
	}
	if st.global != nil {
		_ = st.global.Sync()
	}
}

// installedInstances tracks per-Application loggers installed through Install.
// guarded by stateMu.
var installedInstances []*Instance

// Install makes inst the process-global compatibility logger without retiring
// or closing another active Application's instance. Standalone Init-era
// loggers that are not owned by an active Instance are retired as before.
func Install(inst *Instance) {
	if inst == nil || inst.state == nil {
		return
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	old := current.Load()
	if old != nil && old != inst.state && !ownedInstanceStateLocked(old) {
		retireStateLocked(old)
	}
	found := false
	for _, existing := range installedInstances {
		if existing == inst {
			found = true
			break
		}
	}
	if !found {
		installedInstances = append(installedInstances, inst)
	}
	current.Store(inst.state)
}

// RemoveInstance removes inst from the active-instance stack. If it was the
// compatibility logger, the most recently installed remaining Application
// becomes current; other Application sinks are never closed.
func RemoveInstance(inst *Instance) {
	if inst == nil || inst.state == nil {
		return
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	for i, existing := range installedInstances {
		if existing == inst {
			installedInstances = append(installedInstances[:i], installedInstances[i+1:]...)
			break
		}
	}
	if current.Load() == inst.state {
		var next *loggerState
		for i := len(installedInstances) - 1; i >= 0; i-- {
			if s := installedInstances[i].state; s != nil {
				next = s
				break
			}
		}
		if next != nil {
			current.Store(next)
		} else {
			current.Store(defaultState)
		}
	}
}

func ownedInstanceStateLocked(st *loggerState) bool {
	for _, inst := range installedInstances {
		if inst != nil && inst.state == st {
			return true
		}
	}
	return false
}
