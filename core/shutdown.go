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
// points to land. Registrations are keyed by their preemption request so a
// cleanup only clears the admission it started, never a replacement or an
// active worker sharing the run id.
type inflight struct {
	mu   sync.Mutex
	runs map[string]map[*Preemptor]struct{}
}

type shutdownState struct {
	mu           sync.Mutex
	shuttingDown bool
	incomplete   bool
	completed    bool
	done         chan struct{}
	result       error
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
		return &inflight{runs: make(map[string]map[*Preemptor]struct{})}
	}
	f := &inflight{runs: make(map[string]map[*Preemptor]struct{})}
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
		done := make(chan struct{})
		close(done)
		return &shutdownState{shuttingDown: true, completed: true, done: done}
	}
	st := &shutdownState{done: make(chan struct{})}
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
	set := f.runs[runID]
	if set == nil {
		set = make(map[*Preemptor]struct{})
		f.runs[runID] = set
	}
	set[pre] = struct{}{}
	return nil
}

// endRun clears the registration of one admission whose suspension landed
// at its persisted safe point. A cleanup only removes its own preemption
// request: a replacement or active worker sharing the run id stays
// registered. A run the shutdown deadline cut short stays registered:
// Recover reclaims it as stale.
func (s *Stack) endRun(runID string, pre *Preemptor) {
	f := s.inflightRuns()
	f.mu.Lock()
	if set := f.runs[runID]; set != nil {
		delete(set, pre)
		if len(set) == 0 {
			delete(f.runs, runID)
		}
	}
	f.mu.Unlock()
}

// Shutdown refuses new runs with types.ErrShuttingDown, stops in-flight
// runs by arming their preemption requests and waits until every safe point
// has landed — the run persists its checkpoint and suspends itself, so the
// wait is the flush of pending writes. When the ctx deadline passes with
// runs still in flight it returns types.ErrShutdownIncomplete naming them.
// Concurrent or later callers wait for the first call to finish, bounded by
// their own ctx, and receive the first call's outcome.
func (s *Stack) Shutdown(ctx context.Context) error {
	st := s.getShutdownState()
	st.mu.Lock()
	if st.shuttingDown {
		done := st.done
		st.mu.Unlock()
		return waitShutdown(ctx, st, done)
	}
	st.shuttingDown = true
	done := st.done
	st.mu.Unlock()

	f := s.inflightRuns()
	f.mu.Lock()
	for _, set := range f.runs {
		for pre := range set {
			pre.Preempt()
		}
	}
	f.mu.Unlock()

	if ids := s.waitInflight(ctx, f); len(ids) > 0 {
		result := &ShutdownIncomplete{RunIDs: ids}
		st.mu.Lock()
		st.incomplete = true
		st.result = result
		close(done)
		st.mu.Unlock()
		return result
	}
	inflightMu.Lock()
	delete(inflights, s)
	inflightMu.Unlock()
	st.mu.Lock()
	st.completed = true
	st.result = nil
	close(done)
	st.mu.Unlock()
	return nil
}

// waitShutdown blocks a later Shutdown caller until the first call completes
// or the caller's ctx expires, then returns the shared result. A caller whose
// ctx expires first returns its context error without interrupting the drain.
func waitShutdown(ctx context.Context, st *shutdownState, done <-chan struct{}) error {
	select {
	case <-done:
	case <-ctx.Done():
		select {
		case <-done:
		default:
			return ctx.Err()
		}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.result
}

func (s *Stack) inflightRunIDs() []string {
	inflightMu.Lock()
	f := inflights[s]
	inflightMu.Unlock()
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.runs))
	for id := range f.runs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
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
	probeMu.Lock()
	delete(probes, s)
	probeMu.Unlock()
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
