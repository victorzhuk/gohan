package gohan

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// errFencedInject is the deterministic lease failure the one-shot
// decorator parks between the conditional consume and the token-fenced
// lease acquisition.
var errFencedInject = errors.New("pod died before the resume lease")

// oneShotFenceRuns fails the first token-fenced lease acquisition and
// delegates every later call: the deterministic shape of a pod dying
// between ConsumeIf and ResumingCheckpoint.
type oneShotFenceRuns struct {
	*stores.MemoryRuns
	used atomic.Bool
}

func (r *oneShotFenceRuns) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	if !r.used.Swap(true) {
		return stores.Lease{}, errFencedInject
	}
	return r.MemoryRuns.ResumingCheckpoint(ctx, runID, t, ttl)
}

// raceFenceRuns parks the run on a newer unconsumed human approval in the
// window between the discovery snapshot and the fenced acquire: the
// deterministic shape of a second driver completing the discovered token
// and suspending on B before recovery fences.
type raceFenceRuns struct {
	*stores.MemoryRuns
	cps   *stores.MemoryCheckpoints
	t     *testing.T
	reads atomic.Int32
	moved atomic.Bool
	tokB  types.ResumeToken
}

func (r *raceFenceRuns) move(ctx context.Context, runID string) {
	r.t.Helper()
	owner := types.Principal{Subject: "u1", Tenant: "t1"}
	lease, err := r.Resuming(ctx, runID, stores.LeaseTTL)
	if err != nil {
		r.t.Fatalf("competitor resume: %v", err)
	}
	tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: runID, Flow: "agent"})
	tokB, err := r.cps.Put(WithPrincipal(tokCtx, owner), stores.Checkpoint{
		RunID:      runID,
		SessionID:  "s1",
		Flow:       "agent",
		Reason:     types.HumanApproval,
		Originator: owner,
		Data:       mustJSON(r.t, runtime.State{Turn: 2, HistoryVersion: 1, Pending: pendingCalls("c1")}),
	})
	if err != nil {
		r.t.Fatalf("competitor suspend: %v", err)
	}
	if err := r.SuspendWithReason(r.t.Context(), lease, tokB, types.Preempted); err != nil {
		r.t.Fatalf("competitor park: %v", err)
	}
	r.tokB = tokB
}

func (r *raceFenceRuns) SuspensionToken(ctx context.Context, runID string) (types.ResumeToken, error) {
	tok, err := r.MemoryRuns.SuspensionToken(ctx, runID)
	if err != nil {
		return tok, err
	}
	// The discovery snapshot's fence check still sees A; recovery's own
	// re-read after it is where the competitor lands B.
	if r.reads.Add(1) == 3 && !r.moved.Swap(true) {
		r.move(ctx, runID)
	}
	return r.MemoryRuns.SuspensionToken(ctx, runID)
}

func (r *raceFenceRuns) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	// Recovery that fences on the discovered token never re-reads, so the
	// competitor moves here: the acquire must refuse the obsolete token,
	// never lease B.
	if !r.moved.Swap(true) {
		r.move(ctx, runID)
	}
	return r.MemoryRuns.ResumingCheckpoint(ctx, runID, t, ttl)
}

// frozenPortRuns wraps Runs without the optional PreemptedLister and
// CheckpointRuns surfaces, standing in for a store built before the
// token-fenced resume existed.
type frozenPortRuns struct{ stores.Runs }

// frozenPortCheckpoints keeps the resume surface (Peek, ConsumeIf,
// UpdatePending) and drops the optional discovery lister, standing in for
// a checkpoint store without recovery discovery.
type frozenPortCheckpoints struct {
	stores.Checkpoints
	stores.CheckpointResumer
}

func fixtureConversation(t *testing.T, f *recoverFixture, runs stores.Runs, cps stores.Checkpoints) Conversation {
	t.Helper()
	conv, err := NewConversation(f.stack, "agent", f.rt,
		WithConversationRuns(runs),
		WithConversationCheckpoints(cps),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv
}

func TestRecoveryContract(t *testing.T) {
	t.Run("recovery.empty-continue-consumed", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		conv := fixtureConversation(t, f, &oneShotFenceRuns{MemoryRuns: f.runs}, f.cps)
		tok := f.seedPreempted(t, "r1")

		// The public resume crosses the crash window: the empty
		// continuation is consumed, the lease fails, the run stays
		// Suspended.
		var resumeErr error
		for _, err := range conv.Resume(ctx, tok, Continue()) {
			resumeErr = err
		}
		if !errors.Is(resumeErr, errFencedInject) {
			t.Fatalf("resume error = %v, want the parked lease failure", resumeErr)
		}
		if _, err := f.cps.Peek(ctx, tok); !errors.Is(err, types.ErrTokenConsumed) {
			t.Fatalf("peek after failed resume = %v, want ErrTokenConsumed", err)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended", st)
		}

		// One recovery pass completes the recorded decision exactly once.
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls after second recover = %d, want 1", n)
		}
	})

	t.Run("recovery.consumed-token-fenced", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		raced := &raceFenceRuns{MemoryRuns: f.runs, cps: f.cps, t: t}
		f.stack.stores.Runs = raced
		tokA := f.seedPreempted(t, "r1")
		if _, err := f.cps.Consume(ctx, tokA, Continue()); err != nil {
			t.Fatal(err)
		}

		// Recovery fences on the discovered record's own token: the
		// competitor's newer suspension B is neither acquired nor
		// replayed, and A's recorded decision waits for its own resume
		// path exactly once.
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0: recovery replayed onto the newer suspension", n)
		}
		if st := runState(t, raced, "r1"); st != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended", st)
		}
		if got, err := raced.SuspensionToken(ctx, "r1"); err != nil || got != raced.tokB {
			t.Fatalf("suspension token = %q err %v, want the newer %q", got, err, raced.tokB)
		}
		if _, err := f.cps.Peek(ctx, raced.tokB); err != nil {
			t.Fatalf("peek at B after recovery = %v, want the approval pending", err)
		}
		if _, err := f.cps.Peek(ctx, tokA); !errors.Is(err, types.ErrTokenConsumed) {
			t.Fatalf("peek at consumed A = %v, want ErrTokenConsumed", err)
		}
	})

	t.Run("recovery.preemption-token-consumed", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		conv := fixtureConversation(t, f, f.runs, f.cps)
		tokA := f.seedPreempted(t, "r1")

		// The client recorded its decision on A; the lease never landed.
		if _, err := f.cps.Consume(ctx, tokA, Continue()); err != nil {
			t.Fatal(err)
		}
		// The run re-suspends on a newer token.
		lease2, err := f.runs.Resuming(ctx, "r1", stores.LeaseTTL)
		if err != nil {
			t.Fatal(err)
		}
		owner := types.Principal{Subject: "u1", Tenant: "t1"}
		tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"})
		tokB, err := f.cps.Put(WithPrincipal(tokCtx, owner), stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Flow:       "agent",
			Reason:     types.Preempted,
			Originator: owner,
			Data:       mustJSON(t, runtime.State{Turn: 2, HistoryVersion: 1}),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.SuspendWithReason(t.Context(), lease2, tokB, types.Preempted); err != nil {
			t.Fatal(err)
		}

		// A cannot resume, and B stays the current suspension.
		var resumeErr error
		for _, err := range conv.Resume(ctx, tokA, Continue()) {
			resumeErr = err
		}
		if !errors.Is(resumeErr, types.ErrTokenConsumed) {
			t.Fatalf("resume of consumed token = %v, want ErrTokenConsumed", resumeErr)
		}
		got, err := f.runs.SuspensionToken(ctx, "r1")
		if err != nil || got != tokB {
			t.Fatalf("suspension token = %q err %v, want the newer %q", got, err, tokB)
		}

		// Recovery completes the current suspension exactly once.
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
	})

	t.Run("recovery.human-approval-not-preempted", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		owner := types.Principal{Subject: "u1", Tenant: "t1"}
		tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"})
		tok, err := f.cps.Put(WithPrincipal(tokCtx, owner), stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Flow:       "agent",
			Reason:     types.HumanApproval,
			Originator: owner,
			Data:       mustJSON(t, runtime.State{Turn: 1, HistoryVersion: 1, Pending: pendingCalls("c1")}),
		})
		if err != nil {
			t.Fatal(err)
		}
		// The pod parked the run Preempted at a safe point, but the
		// checkpoint itself still waits on a human approval.
		if err := f.runs.SuspendWithReason(t.Context(), lease, tok, types.Preempted); err != nil {
			t.Fatal(err)
		}

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0: recovery decided the approval", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended", st)
		}
		if _, err := f.cps.Peek(ctx, tok); err != nil {
			t.Fatalf("peek after recovery = %v, want the token pending", err)
		}
	})

	t.Run("recovery.optional-token-surface-absent", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		frozenRuns := &frozenPortRuns{Runs: f.runs}
		frozenCps := &frozenPortCheckpoints{Checkpoints: f.cps, CheckpointResumer: f.cps}
		st, err := testBuild(
			WithStores(stores.Stores{SessionLog: f.log, Runs: frozenRuns, Checkpoints: frozenCps, Journal: f.jnl}),
			WithRecoveryRuntime("agent", f.rt),
		)
		if err != nil {
			t.Fatal(err)
		}
		conv, err := NewConversation(st, "agent", f.rt,
			WithConversationRuns(frozenRuns),
			WithConversationCheckpoints(frozenCps),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		tok := f.seedPreempted(t, "r1")

		// External resume refuses before consuming.
		var resumeErr error
		for _, err := range conv.Resume(ctx, tok, Continue()) {
			resumeErr = err
		}
		if !errors.Is(resumeErr, types.ErrCheckpointIncompatible) {
			t.Fatalf("resume without the fenced surface = %v, want ErrCheckpointIncompatible", resumeErr)
		}
		if _, err := f.cps.Peek(ctx, tok); err != nil {
			t.Fatalf("peek after refused resume = %v, want the token untouched", err)
		}

		// Automatic preempted and consumed recovery skip the unsupported
		// path without error.
		if err := st.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended", st)
		}

		// Ordinary stale-run recovery stays available.
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "stale1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()
		if err := st.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
		if st := runState(t, f.runs, "stale1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}

		// New sends stay available on the frozen store.
		stack, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		stack.stores = stores.Stores{SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
		mem := stores.NewMemoryCheckpoints()
		sendConv, err := NewConversation(stack, "chat", &preemptConvRT{log: &appendSpy{}},
			WithConversationRuns(&frozenPortRuns{Runs: stores.NewMemoryRuns()}),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			WithConversationCheckpoints(&frozenPortCheckpoints{Checkpoints: mem, CheckpointResumer: mem}),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		done := false
		for ev, err := range sendConv.Send(principalCtx(context.Background()), "s-send", userMsg("hi")) {
			if err != nil {
				t.Fatalf("send: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("send without suspension did not finish")
		}
	})

	t.Run("consumed-discovery-frozen-runs-port", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		tok := f.seedPreempted(t, "r1")
		if _, err := f.cps.Consume(ctx, tok, Continue()); err != nil {
			t.Fatal(err)
		}

		// Discovery is bound to the underlying runs and returns the
		// consumed current checkpoint before the frozen run port drops
		// CheckpointRuns.
		ready, err := f.cps.ResumeReady(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(ready) != 1 || ready[0].RunID != "r1" || ready[0].Token != tok {
			t.Fatalf("ResumeReady = %+v, want r1's consumed checkpoint on %q", ready, tok)
		}

		// Recovery through the frozen run port: the token-fenced lease
		// surface is absent, so the consumed pass skips the run without
		// error and never executes the suspension.
		f.stack.stores.Runs = &frozenPortRuns{Runs: f.runs}
		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0", n)
		}
		if st := runState(t, f.runs, "r1"); st != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended", st)
		}
	})

	t.Run("unbound-discovery-lister-refuses", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		f.seedPreempted(t, "r1")
		unbound := stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(func() time.Time { return f.now }))
		st, err := testBuild(
			WithStores(stores.Stores{SessionLog: f.log, Runs: &frozenPortRuns{Runs: f.runs}, Checkpoints: unbound, Journal: f.jnl}),
			WithRecoveryRuntime("agent", f.rt),
		)
		if err != nil {
			t.Fatal(err)
		}

		// Recovery discovery without the run-store binding is not
		// decidable locally: the sweep refuses instead of guessing.
		err = st.Recover(ctx, 10)
		if !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("recover with unbound discovery = %v, want ErrCheckpointIncompatible", err)
		}
	})
}
