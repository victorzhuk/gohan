package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// recoverRuntime is the fake backend Recover re-drives through. It models
// the real step: a batch of pending calls goes through the journal, its
// results append to the session log, then one model call finishes the run.
type recoverRuntime struct {
	journal  stores.Journal
	log      stores.SessionLog
	session  string
	mu       sync.Mutex
	models   int
	executed []string
	replayed []string
	seenInfo []types.RunInfo
	block    chan struct{}
	entered  chan struct{}
}

func (r *recoverRuntime) Name() string                         { return "recover.test" }
func (r *recoverRuntime) Granularity() runtime.StepGranularity { return runtime.GranularityEffect }

func (r *recoverRuntime) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (r *recoverRuntime) modelCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.models
}

func (r *recoverRuntime) calls() (exec, replay []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.executed...), append([]string(nil), r.replayed...)
}

func (r *recoverRuntime) infos() []types.RunInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]types.RunInfo(nil), r.seenInfo...)
}

func (r *recoverRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	if r.block != nil {
		if r.entered != nil {
			select {
			case <-r.entered:
			default:
				close(r.entered)
			}
		}
		<-r.block
		return st, nil, runtime.Continue, nil
	}
	if len(st.Pending) > 0 {
		msg := types.Message{Role: types.RoleAssistant}
		for _, call := range st.Pending {
			key := types.CallKey{SessionID: r.session, CallID: call.ID}
			entry, replayed, err := r.journal.Reserve(ctx, key, call.Name, stores.Fingerprint("fp-"+call.ID), nil)
			if err != nil {
				return st, nil, 0, err
			}
			// A Completed entry replays its recorded result; a Reserved
			// one re-executes with its pinned key.
			if !replayed && entry.State == stores.Completed {
				r.mu.Lock()
				r.replayed = append(r.replayed, call.ID)
				r.mu.Unlock()
			} else {
				r.mu.Lock()
				r.executed = append(r.executed, call.ID)
				r.mu.Unlock()
				entry.Result = types.ToolResult{ID: call.ID, Outcome: types.Succeeded}
				if err := r.journal.Complete(ctx, key, entry.Result); err != nil {
					return st, nil, 0, err
				}
			}
			msg.Blocks = append(msg.Blocks, entry.Result)
		}
		ver, err := r.log.Append(ctx, r.session, st.HistoryVersion, msg)
		if err != nil {
			return st, nil, 0, err
		}
		return runtime.State{Turn: st.Turn + 1, HistoryVersion: ver}, nil, runtime.Continue, nil
	}
	r.mu.Lock()
	r.models++
	if info, ok := types.RunInfoFrom(ctx); ok {
		r.seenInfo = append(r.seenInfo, info)
	}
	r.mu.Unlock()
	return st, nil, runtime.DoneStatus, nil
}

type recoverFixture struct {
	stack *Stack
	runs  *stores.MemoryRuns
	cps   *stores.MemoryCheckpoints
	log   stores.SessionLog
	jnl   stores.Journal
	rt    *recoverRuntime
	now   time.Time
}

// reaperCtx is the harness principal a reaper drive carries; the session
// log scopes appends with it.
func (f *recoverFixture) reaperCtx() context.Context {
	return WithPrincipal(context.Background(), types.Principal{Subject: "reaper", Tenant: "t1"})
}

func newRecoverFixture(t *testing.T, flows ...string) *recoverFixture {
	t.Helper()
	f := &recoverFixture{now: time.Unix(0, 0)}
	tick := func() time.Time { return f.now }
	f.runs = stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	f.cps = stores.NewMemoryCheckpoints(
		stores.WithMemoryCheckpointClock(tick),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		// Recovery discovery consults the runs store for current-token
		// evidence; an unbound checkpoint store refuses it.
		stores.WithMemoryCheckpointRuns(f.runs),
	)
	f.log = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	f.jnl = stores.NewMemoryJournal(stores.WithMemoryJournalClock(tick))
	f.rt = &recoverRuntime{journal: f.jnl, log: f.log, session: "s1"}
	opts := []Option{
		WithStores(stores.Stores{SessionLog: f.log, Runs: f.runs, Checkpoints: f.cps, Journal: f.jnl}),
	}
	for _, flow := range flows {
		opts = append(opts, WithRecoveryRuntime(flow, f.rt))
	}
	st, err := testBuild(opts...)
	if err != nil {
		t.Fatal(err)
	}
	f.stack = st
	return f
}

// seedRun starts a run with a live lease and returns it.
func (f *recoverFixture) seedRun(t *testing.T, run stores.Run) stores.Run {
	t.Helper()
	f.seedRunLease(t, run)
	return run
}

func (f *recoverFixture) seedRunLease(t *testing.T, run stores.Run) (stores.Run, stores.Lease) {
	t.Helper()
	lease, err := f.runs.Start(t.Context(), run, stores.LeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	return run, lease
}

// seedHistory advances the session log to the given version, so a replay
// appending at run.Seq matches.
func (f *recoverFixture) seedHistory(t *testing.T, to int64) {
	t.Helper()
	for i := int64(0); i < to; i++ {
		if _, err := f.log.Append(f.reaperCtx(), "s1", i, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
	}
}

// expire ages the store clock past the lease TTL, so the seeded runs stale.
func (f *recoverFixture) expire() { f.now = f.now.Add(2 * stores.LeaseTTL) }

func pendingCalls(ids ...string) []types.ToolUse {
	calls := make([]types.ToolUse, 0, len(ids))
	for _, id := range ids {
		calls = append(calls, types.ToolUse{ID: id, Name: "create_booking", Args: pendingArgs(id)})
	}
	return calls
}

func pendingArgs(s string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"id": s})
	return b
}

// completeInJournal records a completed journal entry for call id.
func (f *recoverFixture) completeInJournal(t *testing.T, id string) {
	t.Helper()
	k := types.CallKey{SessionID: "s1", CallID: id}
	if _, _, err := f.jnl.Reserve(f.reaperCtx(), k, "create_booking", stores.Fingerprint("fp-"+id), nil); err != nil {
		t.Fatal(err)
	}
	if err := f.jnl.Complete(f.reaperCtx(), k, types.ToolResult{ID: id, Outcome: types.Succeeded}); err != nil {
		t.Fatal(err)
	}
}

func TestRecover(t *testing.T) {
	t.Run("recovery.pod-dies-mid-turn", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.completeInJournal(t, "c1")
		f.seedHistory(t, 3)
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 2, Seq: 3, Pending: pendingCalls("c1", "c2")})
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		exec, replay := f.rt.calls()
		if len(replay) != 1 || replay[0] != "c1" {
			t.Fatalf("replayed = %v, want [c1]", replay)
		}
		if len(exec) != 1 || exec[0] != "c2" {
			t.Fatalf("executed = %v, want [c2]", exec)
		}
		if f.rt.modelCalls() != 1 {
			t.Fatalf("model calls = %d, want 1", f.rt.modelCalls())
		}
		if h := f.runs.SessionLeaseActive(t.Context(), "s1"); h {
			t.Fatal("run still holds a lease after recovery")
		}
	})

	t.Run("recovery.pod-dies-inside-a-side-effect", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		k := types.CallKey{SessionID: "s1", CallID: "c1"}
		if _, _, err := f.jnl.Reserve(t.Context(), k, "create_booking", stores.Fingerprint("fp-c1"), nil); err != nil {
			t.Fatal(err)
		}
		f.seedHistory(t, 1)
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1, Pending: pendingCalls("c1")})
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		exec, replay := f.rt.calls()
		if len(exec) != 1 || exec[0] != "c1" {
			t.Fatalf("executed = %v, want [c1] re-executed", exec)
		}
		if len(replay) != 0 {
			t.Fatalf("a reserved entry replayed: %v", replay)
		}
		entries, err := f.jnl.ByFingerprint(t.Context(), "s1", "fp-c1")
		if err != nil || len(entries) != 1 || entries[0].Key != "c1" {
			t.Fatalf("pinned key lost: entries=%d err=%v key=%q", len(entries), err, entries[0].Key)
		}
	})

	t.Run("recovery.headless-recovery-impossible", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		uncertain := []types.CallKey{{SessionID: "s1", CallID: "c9"}}
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r9", Flow: "unregistered", State: stores.Running, Uncertain: uncertain})
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		// gohan.run.abandoned records the abandonment here; the metric
		// itself lands with telemetry (row 28).
		if f.rt.modelCalls() != 0 {
			t.Fatalf("unregistered flow drove a model call")
		}
		// The session is consistent for the next Send: a new run starts.
		if _, err := f.runs.Start(t.Context(), stores.Run{SessionID: "s1", RunID: "r10", Flow: "agent"}, stores.LeaseTTL); err != nil {
			t.Fatalf("next Send would fail: %v", err)
		}
	})

	t.Run("active run refuses send", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent"})
		events := stores.NewMemoryEventLog()
		conv, err := NewConversation(f.stack, "agent", f.rt,
			WithConversationRuns(f.runs), WithConversationEventLog(events))
		if err != nil {
			t.Fatal(err)
		}
		ctx := WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "t1"})
		for _, err := range conv.Send(ctx, "s1", Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
			if !isErrRunActive(err) {
				t.Fatalf("Send error = %v, want ErrRunActive", err)
			}
		}
		if f.rt.modelCalls() != 0 {
			t.Fatalf("refused Send made %d model calls", f.rt.modelCalls())
		}
	})

	t.Run("identity.nested-spans-and-recovery", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "root", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.seedRun(t, stores.Run{SessionID: "s1/child", RunID: "child", RootRunID: "root", ParentRunID: "root", Depth: 1, Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.seedHistory(t, 1)
		if _, err := f.log.Append(ctx, "s1/child", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		infos := f.rt.infos()
		if len(infos) != 2 {
			t.Fatalf("replayed %d runs, want 2", len(infos))
		}
		if infos[0].RunID != "root" || infos[0].Depth != 0 {
			t.Fatalf("first replayed run = %+v, want the root", infos[0])
		}
		if infos[1].RunID != "child" || infos[1].RootRunID != "root" || infos[1].ParentRunID != "root" || infos[1].Depth != 1 {
			t.Fatalf("child replayed outside the tree: %+v", infos[1])
		}
		// The span-nesting half of this scenario is telemetry's (row 28).
	})

	t.Run("recovery.no-double-run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		f.seedHistory(t, 1)
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = f.stack.Recover(f.reaperCtx(), 10)
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("reaper %d: %v", i, err)
			}
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want exactly one replay", n)
		}
	})

	t.Run("second recover after a completed one is a no-op", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
	})

	t.Run("consumed checkpoint resumes once", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		tokCtx := types.WithRunInfo(t.Context(), types.RunInfo{RunID: "r1"})
		token, err := f.cps.Put(WithPrincipal(tokCtx, types.Principal{Subject: "u1", Tenant: "t1"}), stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Originator: types.Principal{Subject: "u1", Tenant: "t1"},
			Data:       mustJSON(t, runtime.State{Turn: 1}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.Suspend(t.Context(), lease, token); err != nil {
			t.Fatal(err)
		}
		// The client consumed the token, then the pod died before Runs.Resuming.
		if _, err := f.cps.Consume(t.Context(), token, stores.ResumeInput{}); err != nil {
			t.Fatal(err)
		}

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls after second recover = %d, want 1", n)
		}
		final, err := f.runs.ByID(t.Context(), "r1")
		if err != nil {
			t.Fatal(err)
		}
		if final.State != stores.Finished {
			t.Fatalf("run state = %v, want Finished", final.State)
		}
	})

	t.Run("drive without terminal transition fails the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		f.seedHistory(t, 1)
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()
		f.rt.block = make(chan struct{})
		f.rt.entered = make(chan struct{})
		driveCtx, cancel := context.WithCancel(f.reaperCtx())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- f.stack.Recover(driveCtx, 10) }()
		<-f.rt.entered
		cancel()
		close(f.rt.block)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("recover error = %v, want context.Canceled", err)
		}
		final, err := f.runs.ByID(t.Context(), "r1")
		if err != nil {
			t.Fatal(err)
		}
		if final.State != stores.Failed {
			t.Fatalf("run state = %v, want Failed", final.State)
		}
	})

	t.Run("resuming run re-drives from the persisted input", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running})
		tokCtx := types.WithRunInfo(t.Context(), types.RunInfo{RunID: "r1"})
		token, err := f.cps.Put(WithPrincipal(tokCtx, types.Principal{Subject: "u1", Tenant: "t1"}), stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Originator: types.Principal{Subject: "u1", Tenant: "t1"},
			Data:       mustJSON(t, runtime.State{Turn: 3, Pending: pendingCalls("c1")}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.Suspend(t.Context(), lease, token); err != nil {
			t.Fatal(err)
		}
		if _, err := f.runs.Resuming(t.Context(), "r1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		// The client consumed the token on another pod before that pod died.
		if _, err := f.cps.Consume(t.Context(), token, stores.ResumeInput{Verdict: stores.VerdictApprove}); err != nil {
			t.Fatal(err)
		}
		f.expire()

		if err := f.stack.Recover(f.reaperCtx(), 10); err != nil {
			t.Fatal(err)
		}
		exec, _ := f.rt.calls()
		if len(exec) != 1 || exec[0] != "c1" {
			t.Fatalf("executed = %v, want [c1]", exec)
		}
		if f.rt.modelCalls() != 1 {
			t.Fatalf("model calls = %d, want 1", f.rt.modelCalls())
		}
	})
}

func isErrRunActive(err error) bool {
	return errors.Is(err, types.ErrRunActive)
}

// reasonRuns records the terminal write finishRun narrows to, so an
// abandonment's state and stop reason are observable at the store seam.
type reasonRuns struct {
	*stores.MemoryRuns
	calls  int
	state  stores.RunState
	reason types.StopReason
}

func (r *reasonRuns) FinishWithReason(ctx context.Context, l stores.Lease, state stores.RunState, uncertain []types.CallKey, resultRef string, reason types.StopReason) error {
	r.calls++
	r.state, r.reason = state, reason
	return r.MemoryRuns.FinishWithReason(ctx, l, state, uncertain, resultRef, reason)
}

func TestAbandonedRunStopReason(t *testing.T) {
	t.Run("recovery.abandoned-run-records-stop-reason", func(t *testing.T) {
		rec := &reasonRuns{MemoryRuns: stores.NewMemoryRuns()}
		stack, err := testBuild(WithStores(stores.Stores{Runs: rec}))
		if err != nil {
			t.Fatal(err)
		}
		lease, err := rec.Start(t.Context(), stores.Run{SessionID: "s1", RunID: "run-1", Flow: "agent"}, stores.LeaseTTL)
		if err != nil {
			t.Fatal(err)
		}
		if err := stack.abandonRun(t.Context(), lease, stores.Run{RunID: "run-1", SessionID: "s1"}); err != nil {
			t.Fatal(err)
		}
		if rec.calls != 1 {
			t.Fatalf("FinishWithReason calls = %d, want 1", rec.calls)
		}
		if rec.state != stores.Failed || rec.reason != types.StopFailed {
			t.Fatalf("recorded state = %v reason = %v, want %v/%v", rec.state, rec.reason, stores.Failed, types.StopFailed)
		}
		run, err := rec.ByID(t.Context(), "run-1")
		if err != nil {
			t.Fatal(err)
		}
		if run.State != stores.Failed {
			t.Fatalf("run state = %v, want %v", run.State, stores.Failed)
		}
	})
}

// unboundVerifier is a verifier whose audit log is unbound: every
// Reconcile fails with ErrVerifyAuditUnbound.
type unboundVerifier struct{}

func (unboundVerifier) Reconcile(context.Context, string, json.RawMessage, types.CallKey, types.ToolResult) (types.ToolResult, bool, error) {
	return types.ToolResult{}, false, types.ErrVerifyAuditUnbound
}

// sweepOnlyHandles is a sandbox handle set whose sweep closes nothing, so
// a witness wires handles without a coordinator.
type sweepOnlyHandles struct{}

func (sweepOnlyHandles) Acquire(context.Context, string, types.WorkspaceOwner) (types.Workspace, error) {
	return nil, nil
}

func (sweepOnlyHandles) Publish(context.Context, string, types.WorkspaceOwner) (types.WorkspaceSnapshot, error) {
	return types.WorkspaceSnapshot{}, nil
}

func (sweepOnlyHandles) Release(context.Context, string, types.WorkspaceOwner) error { return nil }

func (sweepOnlyHandles) Sweep(context.Context, int) error { return nil }

// recordingStack rebuilds the fixture's stack over a runs store that
// records the state and stop reason each terminal write lands.
func (f *recoverFixture) recordingStack(t *testing.T, extra ...Option) (*Stack, *reasonRuns) {
	t.Helper()
	rec := &reasonRuns{MemoryRuns: f.runs}
	st, err := testBuild(append([]Option{
		WithStores(stores.Stores{SessionLog: f.log, Runs: rec, Checkpoints: f.cps, Journal: f.jnl}),
		WithRecoveryRuntime("agent", f.rt),
	}, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	return st, rec
}

// seedConsumed parks runID on a checkpoint a client already consumed with
// in: the crash interval the consumed pass re-drives.
func (f *recoverFixture) seedConsumed(t *testing.T, runID string, cp stores.Checkpoint, in stores.ResumeInput) {
	t.Helper()
	_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: runID, Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
	cp.RunID = runID
	ctx := types.WithRunInfo(f.reaperCtx(), types.RunInfo{SessionID: "s1", RunID: runID, Flow: "agent"})
	token, err := f.cps.Put(ctx, cp)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Suspend(t.Context(), lease, token); err != nil {
		t.Fatal(err)
	}
	if _, err := f.cps.Consume(t.Context(), token, in); err != nil {
		t.Fatal(err)
	}
}

// wantAbandoned asserts one terminal write closed the run Failed with
// StopFailed and nothing was driven.
func (f *recoverFixture) wantAbandoned(t *testing.T, rec *reasonRuns, runID string) {
	t.Helper()
	if rec.calls != 1 || rec.state != stores.Failed || rec.reason != types.StopFailed {
		t.Fatalf("terminal writes = %d state = %v reason = %v, want one %v/%v", rec.calls, rec.state, rec.reason, stores.Failed, types.StopFailed)
	}
	run, err := f.runs.ByID(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.State != stores.Failed {
		t.Fatalf("run state = %v, want %v", run.State, stores.Failed)
	}
	if exec, _ := f.rt.calls(); len(exec) != 0 || f.rt.modelCalls() != 0 {
		t.Fatalf("abandoned run drove work: executed %v, model calls %d", exec, f.rt.modelCalls())
	}
}

func TestRecoverAbandonmentRoutes(t *testing.T) {
	u1 := types.Principal{Subject: "u1", Tenant: "t1"}
	reaper := types.Principal{Subject: "reaper", Tenant: "t1"}
	running := stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1}
	plain := mustJSON(t, runtime.State{Turn: 1})

	t.Run("reclaimed run with an unreplayable checkpoint is abandoned", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		_, lease := f.seedRunLease(t, running)
		token, err := f.cps.Put(types.WithRunInfo(f.reaperCtx(), types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"}), stores.Checkpoint{RunID: "r1", SessionID: "s1", Flow: "agent", Originator: u1, Data: []byte("not a checkpoint")})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.Suspend(t.Context(), lease, token); err != nil {
			t.Fatal(err)
		}
		if _, err := f.runs.Resuming(t.Context(), "r1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		f.expire()

		if err := st.Recover(f.reaperCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("consumed checkpoint that cannot replay is abandoned", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Originator: u1, Data: []byte("not a checkpoint")}, Continue())

		if err := st.Recover(f.reaperCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("reclaimed run with an unresolved recovery context is abandoned", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		sealed := errors.New("vault sealed")
		st, rec := f.recordingStack(t, WithCredentialSource(&recordingCreds{err: sealed}))
		f.seedHistory(t, 1)
		f.seedRun(t, running)
		f.expire()

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, sealed) {
			t.Fatalf("recover error = %v, want vault sealed", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("consumed checkpoint with an unresolved recovery context is abandoned", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		sealed := errors.New("vault sealed")
		st, rec := f.recordingStack(t, WithCredentialSource(&recordingCreds{err: sealed}))
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Originator: u1, Data: plain}, Continue())

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, sealed) {
			t.Fatalf("recover error = %v, want vault sealed", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("missing checkpoint store abandons the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		st.stores.Checkpoints = nil
		f.seedHistory(t, 1)
		f.seedRun(t, running)
		f.expire()

		err := st.Recover(f.reaperCtx(), 10)
		if err == nil || !strings.Contains(err.Error(), "no checkpoint store to suspend through") {
			t.Fatalf("recover error = %v, want no checkpoint store to suspend through", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("receipt recording failure abandons the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		data, derr := encodeCheckpoint(checkpointEnvelope{Run: types.RunInfo{SessionID: "missing", RunID: "r1", Flow: "agent"}, Generation: 1, State: runtime.State{Turn: 1, Pending: pendingCalls("c1")}})
		if derr != nil {
			t.Fatal(derr)
		}
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "missing", Flow: "agent", Backend: f.rt.Name(), Reason: types.AwaitingBatch, Originator: u1, Data: data}, stores.ResumeInput{Approver: &u1})

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("recover error = %v, want ErrSessionNotFound", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("chained decision failure abandons the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		if _, err := f.log.Append(WithPrincipal(t.Context(), u1), "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Child: "cp_child", Originator: u1, Data: plain}, Continue())

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("recover error = %v, want ErrCheckpointIncompatible", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("journal reconciliation failure abandons the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t, WithVerifier(unboundVerifier{}))
		f.seedHistory(t, 1)
		if _, _, err := f.jnl.Reserve(f.reaperCtx(), types.CallKey{SessionID: "s1", CallID: "c1"}, "create_booking", stores.Fingerprint("fp-c1"), nil); err != nil {
			t.Fatal(err)
		}
		f.seedRun(t, running)
		f.expire()

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, types.ErrVerifyAuditUnbound) {
			t.Fatalf("recover error = %v, want ErrVerifyAuditUnbound", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})

	t.Run("workspace restore failure abandons the run", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		st, rec := f.recordingStack(t)
		st.sandboxHandles = sweepOnlyHandles{}
		f.seedHistory(t, 1)
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Originator: reaper, Data: plain, Workspace: "ref-1", WorkspaceGeneration: 2}, Continue())

		err := st.Recover(f.reaperCtx(), 10)
		if !errors.Is(err, types.ErrVersionConflict) {
			t.Fatalf("recover error = %v, want ErrVersionConflict", err)
		}
		f.wantAbandoned(t, rec, "r1")
	})
}

// blockingRecoveryControlLog pauses the first control read inside the
// session gate so the test can start Shutdown while recovery holds the
// gate and has not admitted the run.
type blockingRecoveryControlLog struct {
	*stores.MemorySessionLog
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (l *blockingRecoveryControlLog) Control(ctx context.Context, sessionID string) (stores.SessionControl, error) {
	c, err := l.MemorySessionLog.Control(ctx, sessionID)
	l.once.Do(func() {
		close(l.entered)
		<-l.release
	})
	return c, err
}

func TestRecoveryControlGate(t *testing.T) {
	t.Run("lifecycle.consumed-recovery-control-gated", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		owner := types.Principal{Subject: "u1", Tenant: "t1"}
		ownerCtx := WithPrincipal(context.Background(), owner)
		if _, err := f.log.Append(ownerCtx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
		f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Flow: "agent", Originator: owner, Data: mustJSON(t, runtime.State{Turn: 1, HistoryVersion: 1})}, Continue())
		mlog, ok := f.log.(*stores.MemorySessionLog)
		if !ok {
			t.Fatalf("recover session log is %T, want *stores.MemorySessionLog", f.log)
		}
		if err := mlog.SetControl(ownerCtx, "s1", stores.ControlHuman); err != nil {
			t.Fatalf("set human control: %v", err)
		}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatalf("Recover under human control: %v", err)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls under human control = %d, want 0", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Suspended {
			t.Fatalf("run state under human control = %v, want Suspended", st)
		}
		ready, err := f.cps.ResumeReady(ctx, 10)
		if err != nil {
			t.Fatalf("ResumeReady: %v", err)
		}
		if len(ready) != 1 || ready[0].RunID != "r1" {
			t.Fatalf("ResumeReady = %+v, want the consumed checkpoint kept", ready)
		}
		if err := mlog.SetControl(ownerCtx, "s1", stores.ControlAgent); err != nil {
			t.Fatalf("set agent control: %v", err)
		}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatalf("Recover under agent control: %v", err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls under agent control = %d, want 1", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Finished {
			t.Fatalf("run state under agent control = %v, want Finished", st)
		}
	})
}

func TestRecoveryShutdownAdmission(t *testing.T) {
	t.Run("lifecycle.recovery-shutdown-admission", func(t *testing.T) {
		t.Run("consumed checkpoint refused before lease", func(t *testing.T) {
			f := newRecoverFixture(t, "agent")
			ctx := f.reaperCtx()
			counted := &leaseCountingRuns{MemoryRuns: f.runs}
			f.stack.stores.Runs = counted
			log := &blockingRecoveryControlLog{
				MemorySessionLog: f.log.(*stores.MemorySessionLog),
				entered:          make(chan struct{}),
				release:          make(chan struct{}),
			}
			f.stack.stores.SessionLog = log
			f.seedConsumed(t, "r1", stores.Checkpoint{SessionID: "s1", Flow: "agent", Originator: types.Principal{Subject: "u1", Tenant: "t1"}, Data: mustJSON(t, runtime.State{Turn: 1})}, Continue())

			done := make(chan error, 1)
			go func() { done <- f.stack.Recover(ctx, 10) }()
			<-log.entered
			if err := f.stack.Shutdown(context.Background()); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			close(log.release)
			if err := <-done; !errors.Is(err, types.ErrShuttingDown) {
				t.Fatalf("Recover = %v, want ErrShuttingDown", err)
			}
			if got := counted.leases(); got != 0 {
				t.Fatalf("leases after shutdown fence = %d, want 0", got)
			}
			if n := f.rt.modelCalls(); n != 0 {
				t.Fatalf("model calls after shutdown fence = %d, want 0", n)
			}
			if st := runState(t, f.runs, "r1"); st != stores.Suspended {
				t.Fatalf("run state after shutdown fence = %v, want Suspended", st)
			}
			ready, err := f.cps.ResumeReady(ctx, 10)
			if err != nil {
				t.Fatalf("ResumeReady: %v", err)
			}
			if len(ready) != 1 || ready[0].RunID != "r1" {
				t.Fatalf("ResumeReady = %+v, want the consumed checkpoint kept", ready)
			}
		})

		t.Run("preempted token not consumed", func(t *testing.T) {
			f := newRecoverFixture(t, "agent")
			ctx := f.reaperCtx()
			counted := &leaseCountingRuns{MemoryRuns: f.runs}
			f.stack.stores.Runs = counted
			log := &blockingRecoveryControlLog{
				MemorySessionLog: f.log.(*stores.MemorySessionLog),
				entered:          make(chan struct{}),
				release:          make(chan struct{}),
			}
			f.stack.stores.SessionLog = log
			tok := f.seedPreempted(t, "pre1")

			done := make(chan error, 1)
			go func() { done <- f.stack.Recover(ctx, 10) }()
			<-log.entered
			if err := f.stack.Shutdown(context.Background()); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			close(log.release)
			if err := <-done; !errors.Is(err, types.ErrShuttingDown) {
				t.Fatalf("Recover = %v, want ErrShuttingDown", err)
			}
			if got := counted.leases(); got != 0 {
				t.Fatalf("leases after shutdown fence = %d, want 0", got)
			}
			if n := f.rt.modelCalls(); n != 0 {
				t.Fatalf("model calls after shutdown fence = %d, want 0", n)
			}
			if _, err := f.cps.Peek(ctx, tok); err != nil {
				t.Fatalf("preempted token consumed across shutdown fence: %v", err)
			}
			if st := runState(t, f.runs, "pre1"); st != stores.Suspended {
				t.Fatalf("run state after shutdown fence = %v, want Suspended", st)
			}
		})
	})
}
