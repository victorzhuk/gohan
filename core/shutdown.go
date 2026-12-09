package gohan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// ShutdownIncomplete names the runs still in flight when the shutdown
// deadline passed. It satisfies errors.Is against
// types.ErrShutdownIncomplete.
type ShutdownIncomplete struct {
	RunIDs []string
}

func (e *ShutdownIncomplete) Error() string {
	return fmt.Sprintf("gohan: shutdown deadline passed with %d run(s) in flight", len(e.RunIDs))
}

func (e *ShutdownIncomplete) Is(target error) bool {
	return target == types.ErrShutdownIncomplete
}

// The run registry lives beside the Stack struct because build.go belongs to
// another chunk this wave: state is keyed by *Stack until the run entry
// point lands and the fields move into Stack. A run registers through
// beginRun before Runs.Start and clears through endRun at its safe point;
// Shutdown arms every registered preemption request and waits for the safe
// points to land.
type inflight struct {
	mu   sync.Mutex
	runs map[string]*Preemptor
}

type shutdownState struct {
	mu           sync.Mutex
	shuttingDown bool
	incomplete   bool
	completed    bool
}

var (
	inflightMu     sync.Mutex
	inflights      = map[*Stack]*inflight{}
	shutdownMu     sync.Mutex
	shutdownStates = map[*Stack]*shutdownState{}
)

func (s *Stack) inflightRuns() *inflight {
	inflightMu.Lock()
	defer inflightMu.Unlock()
	if f, ok := inflights[s]; ok {
		return f
	}
	if s.closed.Load() {
		// Close released the registries: an empty detached registry
		// keeps readers working without recreating an entry.
		return &inflight{runs: make(map[string]*Preemptor)}
	}
	f := &inflight{runs: make(map[string]*Preemptor)}
	inflights[s] = f
	return f
}

func (s *Stack) getShutdownState() *shutdownState {
	shutdownMu.Lock()
	defer shutdownMu.Unlock()
	if st, ok := shutdownStates[s]; ok {
		return st
	}
	if s.closed.Load() {
		return &shutdownState{shuttingDown: true}
	}
	st := &shutdownState{}
	shutdownStates[s] = st
	return st
}

func (s *Stack) shuttingDown() bool {
	st := s.getShutdownState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.shuttingDown
}

// beginRun admits a run the stack will drive and returns
// types.ErrShuttingDown once Shutdown has begun, before Runs.Start.
// The refusal check and the registration hold both locks together, so a
// run is either refused or registered atomically: Shutdown cannot arm
// the preemption set between the check and the insert, and a run that
// passes the check is never unregistered. The lock order is the shutdown
// flag first, the registry second; Shutdown takes each in turn without
// nesting, so no wait cycle exists.
func (s *Stack) beginRun(runID string, pre *Preemptor) error {
	st := s.getShutdownState()
	f := s.inflightRuns()
	st.mu.Lock()
	defer st.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if st.shuttingDown {
		return types.ErrShuttingDown
	}
	f.runs[runID] = pre
	return nil
}

// endRun clears a run whose suspension landed at its persisted safe point.
// A run the shutdown deadline cut short stays registered: Recover reclaims
// it as stale.
func (s *Stack) endRun(runID string) {
	f := s.inflightRuns()
	f.mu.Lock()
	delete(f.runs, runID)
	f.mu.Unlock()
}

// Shutdown refuses new runs with types.ErrShuttingDown, stops in-flight
// runs by arming their preemption requests and waits until every safe point
// has landed — the run persists its checkpoint and suspends itself, so the
// wait is the flush of pending writes. When the ctx deadline passes with
// runs still in flight it returns types.ErrShutdownIncomplete naming them.
// Calls after the first return nil.
func (s *Stack) Shutdown(ctx context.Context) error {
	st := s.getShutdownState()
	st.mu.Lock()
	if st.shuttingDown {
		st.mu.Unlock()
		return nil
	}
	st.shuttingDown = true
	st.mu.Unlock()

	f := s.inflightRuns()
	f.mu.Lock()
	for _, pre := range f.runs {
		pre.Preempt()
	}
	f.mu.Unlock()

	if ids := s.waitInflight(ctx, f); len(ids) > 0 {
		st.mu.Lock()
		st.incomplete = true
		st.mu.Unlock()
		return &ShutdownIncomplete{RunIDs: ids}
	}
	inflightMu.Lock()
	delete(inflights, s)
	inflightMu.Unlock()
	st.mu.Lock()
	st.completed = true
	st.mu.Unlock()
	return nil
}

// ErrNotShutDown reports a Close that cannot run: no Shutdown completed,
// one is still draining, or the last one ended incomplete.
var ErrNotShutDown = errors.New("gohan: stack is not shut down")

// Close releases the stack-keyed in-flight and shutdown registries. It runs
// only after Shutdown returned nil: it refuses with ErrNotShutDown when no
// shutdown completed or the last one was incomplete, and with
// *ShutdownIncomplete while runs are still registered. Close only reads the
// registries: a refused call leaves no entry behind. Calls after the first
// return nil.
func (s *Stack) Close() error {
	if s.closed.Load() {
		return nil
	}
	shutdownMu.Lock()
	st, ok := shutdownStates[s]
	shutdownMu.Unlock()
	if s.closed.Load() {
		// A concurrent Close released the registries between the map
		// read and here.
		return nil
	}
	if !ok {
		return ErrNotShutDown
	}
	st.mu.Lock()
	incomplete := st.incomplete
	completed := st.completed
	st.mu.Unlock()
	if s.closed.Load() {
		// A concurrent Close released the registries between the flag
		// read and here.
		return nil
	}
	if !completed || incomplete {
		return ErrNotShutDown
	}
	inflightMu.Lock()
	f := inflights[s]
	inflightMu.Unlock()
	var ids []string
	if f != nil {
		f.mu.Lock()
		for id := range f.runs {
			ids = append(ids, id)
		}
		f.mu.Unlock()
		slices.Sort(ids)
	}
	if len(ids) > 0 {
		return &ShutdownIncomplete{RunIDs: ids}
	}
	s.closed.Store(true)
	inflightMu.Lock()
	delete(inflights, s)
	inflightMu.Unlock()
	shutdownMu.Lock()
	delete(shutdownStates, s)
	shutdownMu.Unlock()
	return nil
}

func (s *Stack) waitInflight(ctx context.Context, f *inflight) []string {
	t := time.NewTicker(time.Millisecond)
	defer t.Stop()
	for {
		f.mu.Lock()
		if len(f.runs) == 0 {
			f.mu.Unlock()
			return nil
		}
		ids := make([]string, 0, len(f.runs))
		for id := range f.runs {
			ids = append(ids, id)
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			slices.Sort(ids)
			return ids
		case <-t.C:
		}
	}
}
