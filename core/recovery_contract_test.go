package gohan

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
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

type faultyByIDRuns struct {
	*stores.MemoryRuns
	err error
}

func (r *faultyByIDRuns) ByID(context.Context, string) (stores.Run, error) {
	return stores.Run{}, r.err
}

// rejectFirstRunResultLog rejects the first durable current-run tool-result
// append and advances the run clock there, the deterministic shape of a pod
// dying after tool execution but before the result becomes durable.
type rejectFirstRunResultLog struct {
	*stores.MemorySessionLog

	mu       sync.Mutex
	expire   func()
	rejected bool
	runID    string
}

var errInjectedResultAppend = errors.New("injected tool-result append failure")

func (l *rejectFirstRunResultLog) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	info, active := types.RunInfoFrom(ctx)
	if active && info.RunID != "" && containsToolResult(msgs) {
		l.mu.Lock()
		if !l.rejected {
			l.rejected = true
			l.runID = info.RunID
			l.mu.Unlock()
			l.expire()
			return 0, errInjectedResultAppend
		}
		l.mu.Unlock()
	}
	return l.MemorySessionLog.Append(ctx, sessionID, expectedVersion, msgs...)
}

func (l *rejectFirstRunResultLog) injectedRun() (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.runID, l.rejected
}

func containsToolResult(msgs []types.Message) bool {
	for _, msg := range msgs {
		for _, block := range msg.Blocks {
			if _, ok := block.(types.ToolResult); ok {
				return true
			}
		}
	}
	return false
}

type idempotentNoteTool struct{ *nrrNoteTool }

func (t idempotentNoteTool) Spec() types.ToolSpec {
	spec := t.nrrNoteTool.Spec()
	spec.Effect = types.Idempotent
	return spec
}

type exclusiveRecoveryRuntime struct {
	active  atomic.Int32
	overlap atomic.Bool
	steps   atomic.Int32
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newExclusiveRecoveryRuntime() *exclusiveRecoveryRuntime {
	return &exclusiveRecoveryRuntime{entered: make(chan struct{}), release: make(chan struct{})}
}

func (r *exclusiveRecoveryRuntime) Name() string { return "exclusive" }
func (r *exclusiveRecoveryRuntime) Granularity() runtime.StepGranularity {
	return runtime.GranularityEffect
}

func (r *exclusiveRecoveryRuntime) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (r *exclusiveRecoveryRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	r.steps.Add(1)
	if r.active.Add(1) != 1 {
		r.overlap.Store(true)
	}
	defer r.active.Add(-1)
	r.once.Do(func() { close(r.entered) })
	select {
	case <-r.release:
	case <-ctx.Done():
		return st, nil, runtime.Continue, ctx.Err()
	}
	return st, nil, runtime.DoneStatus, nil
}

// waitContext signals when Done is observed, so the test cancels a sweep
// only after it waits on the recovery gate.
type waitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *waitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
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

	t.Run("recovery.nil-checkpoints-safe", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		f.seedPreempted(t, "pre1")
		f.seedPreempted(t, "res1")
		if _, err := f.runs.Resuming(ctx, "res1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		if _, err := f.log.Append(ctx, "s2", 0, userMsg("hi")); err != nil {
			t.Fatal(err)
		}
		f.seedRun(t, stores.Run{SessionID: "s2", RunID: "run2", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()
		st, err := testBuild(
			WithStores(stores.Stores{SessionLog: f.log, Runs: f.runs, Journal: f.jnl}),
			WithRecoveryRuntime("agent", f.rt),
		)
		if err != nil {
			t.Fatal(err)
		}
		err = st.Recover(ctx, 10)
		if err == nil || !strings.Contains(err.Error(), "no checkpoint store") {
			t.Fatalf("recover with nil checkpoints = %v, want no-checkpoint-store error from the stale pass", err)
		}
		if got := runState(t, f.runs, "pre1"); got != stores.Suspended {
			t.Fatalf("preempted run state = %v, want Suspended", got)
		}
		if got := runState(t, f.runs, "res1"); got != stores.Resuming {
			t.Fatalf("resuming run state = %v, want Resuming", got)
		}
		if got := runState(t, f.runs, "run2"); got != stores.Failed {
			t.Fatalf("stale run state = %v, want Failed", got)
		}
	})

	t.Run("recovery.byid-error-propagates", func(t *testing.T) {
		errByID := errors.New("byid unavailable")

		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		tok := f.seedPreempted(t, "r1")
		if _, err := f.cps.Consume(ctx, tok, Continue()); err != nil {
			t.Fatal(err)
		}
		f.stack.stores.Runs = &faultyByIDRuns{MemoryRuns: f.runs, err: errByID}
		if err := f.stack.Recover(ctx, 10); !errors.Is(err, errByID) {
			t.Fatalf("recover with failing ByID lookup = %v, want %v", err, errByID)
		}
		if n := f.rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0", n)
		}

		f2 := newRecoverFixture(t, "agent")
		ctx2 := f2.reaperCtx()
		f2.seedHistory(t, 1)
		f2.seedRun(t, stores.Run{SessionID: "s1", RunID: "r2", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f2.expire()
		f2.stack.stores.Runs = &faultyByIDRuns{MemoryRuns: f2.runs, err: errByID}
		if err := f2.stack.Recover(ctx2, 10); !errors.Is(err, errByID) {
			t.Fatalf("recover with failing terminal verification = %v, want %v", err, errByID)
		}
		if n := f2.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
	})

	t.Run("recovery.replay-skips-settled-resume", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		// The session belongs to the originator the recovered drive runs
		// as, so its replayed reads and appends pass the session scope.
		owner := types.Principal{Subject: "u1", Tenant: "t1"}
		ownerCtx := WithPrincipal(ctx, owner)
		if _, err := f.log.Append(ownerCtx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
		_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"})
		// A human approval must arrive as a versioned envelope: a legacy
		// raw state cannot prove the approval request, so recovery
		// abandons the run instead of replaying it.
		data, err := encodeCheckpoint(checkpointEnvelope{
			Run:        types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"},
			Generation: 1,
			State:      runtime.State{Turn: 1, HistoryVersion: 1, Pending: pendingCalls("c1")},
		})
		if err != nil {
			t.Fatal(err)
		}
		cp := stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Flow:       "agent",
			Backend:    f.rt.Name(),
			Reason:     types.HumanApproval,
			Originator: owner,
			Data:       data,
		}
		tok, err := f.cps.Put(WithPrincipal(tokCtx, owner), cp)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.SuspendWithReason(t.Context(), lease, tok, types.HumanApproval); err != nil {
			t.Fatal(err)
		}
		if _, err := f.cps.Consume(ctx, tok, stores.ResumeInput{Verdict: stores.VerdictApprove}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.runs.Resuming(ctx, "r1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		settled := stampResumeSettlement(withResumeSettlement(ownerCtx, cp), types.Message{
			ID:     resultID(1) + "-c1",
			Role:   types.RoleUser,
			Blocks: []types.Block{types.ToolResult{ID: "c1", Outcome: types.Succeeded}},
		})
		if _, err := f.log.Append(ownerCtx, "s1", 1, settled); err != nil {
			t.Fatal(err)
		}
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if exec, _ := f.rt.calls(); len(exec) != 0 {
			t.Fatalf("executed calls = %v, want none: the settled call ran again", exec)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1 (run state %v)", n, runState(t, f.runs, "r1"))
		}
		h, err := f.log.Load(ownerCtx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		results := 0
		for _, msg := range h.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok && tr.ID == "c1" {
					results++
				}
			}
		}
		if results != 1 {
			t.Fatalf("settled results for c1 = %d, want 1: replay appended a duplicate", results)
		}
		if got := runState(t, f.runs, "r1"); got != stores.Finished {
			t.Fatalf("run state = %v, want Finished", got)
		}

		t.Run("settlement-other-checkpoint-ignored", func(t *testing.T) {
			f := newRecoverFixture(t, "agent")
			ctx := f.reaperCtx()
			owner := types.Principal{Subject: "u1", Tenant: "t1"}
			ownerCtx := WithPrincipal(ctx, owner)
			if _, err := f.log.Append(ownerCtx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
				t.Fatal(err)
			}
			_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
			tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"})
			data, err := encodeCheckpoint(checkpointEnvelope{
				Run:        types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"},
				Generation: 1,
				State:      runtime.State{Turn: 1, HistoryVersion: 1, Pending: pendingCalls("c1")},
			})
			if err != nil {
				t.Fatal(err)
			}
			cp := stores.Checkpoint{
				RunID:      "r1",
				SessionID:  "s1",
				Flow:       "agent",
				Backend:    f.rt.Name(),
				Reason:     types.HumanApproval,
				Originator: owner,
				Data:       data,
			}
			tok, err := f.cps.Put(WithPrincipal(tokCtx, owner), cp)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.runs.SuspendWithReason(t.Context(), lease, tok, types.HumanApproval); err != nil {
				t.Fatal(err)
			}
			if _, err := f.cps.Consume(ctx, tok, stores.ResumeInput{Verdict: stores.VerdictApprove}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.runs.Resuming(ctx, "r1", stores.LeaseTTL); err != nil {
				t.Fatal(err)
			}
			otherData, err := encodeCheckpoint(checkpointEnvelope{
				Run:        types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"},
				Generation: 2,
				State:      runtime.State{Turn: 1, HistoryVersion: 1, Pending: pendingCalls("c1")},
			})
			if err != nil {
				t.Fatal(err)
			}
			otherCP := cp
			otherCP.Data = otherData
			settled := stampResumeSettlement(withResumeSettlement(ownerCtx, otherCP), types.Message{
				ID:     resultID(1) + "-other-checkpoint",
				Role:   types.RoleUser,
				Blocks: []types.Block{types.ToolResult{ID: "c1", Outcome: types.Succeeded}},
			})
			if _, err := f.log.Append(ownerCtx, "s1", 1, settled); err != nil {
				t.Fatal(err)
			}
			f.expire()

			if err := f.stack.Recover(ctx, 10); err != nil {
				t.Fatal(err)
			}
			if exec, _ := f.rt.calls(); !slices.Equal(exec, []string{"c1"}) {
				t.Fatalf("executed calls = %v, want [c1]: a result settled under other checkpoint bytes skipped the call", exec)
			}
			if n := f.rt.modelCalls(); n != 1 {
				t.Fatalf("model calls = %d, want 1", n)
			}
		})
	})

	t.Run("unscoped settlement ignored", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		owner := types.Principal{Subject: "u1", Tenant: "t1"}
		ownerCtx := WithPrincipal(ctx, owner)
		if _, err := f.log.Append(ownerCtx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "m"}}}); err != nil {
			t.Fatal(err)
		}
		_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		tokCtx := types.WithRunInfo(ctx, types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"})
		data, err := encodeCheckpoint(checkpointEnvelope{
			Run:        types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "agent"},
			Generation: 1,
			State:      runtime.State{Turn: 1, HistoryVersion: 1, Pending: pendingCalls("c1")},
		})
		if err != nil {
			t.Fatal(err)
		}
		cp := stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Flow:       "agent",
			Backend:    f.rt.Name(),
			Reason:     types.HumanApproval,
			Originator: owner,
			Data:       data,
		}
		tok, err := f.cps.Put(WithPrincipal(tokCtx, owner), cp)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.runs.SuspendWithReason(t.Context(), lease, tok, types.HumanApproval); err != nil {
			t.Fatal(err)
		}
		if _, err := f.cps.Consume(ctx, tok, stores.ResumeInput{Verdict: stores.VerdictApprove}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.runs.Resuming(ctx, "r1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		unmarked := types.Message{
			ID:     resultID(1) + "-unmarked",
			Role:   types.RoleUser,
			Blocks: []types.Block{types.ToolResult{ID: "c1", Outcome: types.Succeeded}},
		}
		otherCP := cp
		otherCP.RunID = "r2"
		wrongScope := stampResumeSettlement(withResumeSettlement(ownerCtx, otherCP), types.Message{
			ID:     resultID(1) + "-wrong",
			Role:   types.RoleUser,
			Blocks: []types.Block{types.ToolResult{ID: "c1", Outcome: types.Succeeded}},
		})
		if _, err := f.log.Append(ownerCtx, "s1", 1, unmarked, wrongScope); err != nil {
			t.Fatal(err)
		}
		f.expire()

		if err := f.stack.Recover(ctx, 10); err != nil {
			t.Fatal(err)
		}
		if exec, _ := f.rt.calls(); !slices.Equal(exec, []string{"c1"}) {
			t.Fatalf("executed calls = %v, want [c1]: an unscoped same-id result skipped the call", exec)
		}
		if n := f.rt.modelCalls(); n != 1 {
			t.Fatalf("model calls = %d, want 1", n)
		}
		if got := runState(t, f.runs, "r1"); got != stores.Finished {
			t.Fatalf("run state = %v, want Finished", got)
		}
	})

	t.Run("recovery.concurrent-runtime-isolated", func(t *testing.T) {
		f := newRecoverFixture(t, "agent")
		ctx := f.reaperCtx()
		f.seedHistory(t, 1)
		if _, err := f.log.Append(ctx, "s2", 0, userMsg("hi")); err != nil {
			t.Fatal(err)
		}
		// Distinct heartbeats order the candidates r1 before r2, so the
		// first limited sweep owns r1 and the second sees only r2.
		f.seedRun(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.now = f.now.Add(time.Second)
		f.seedRun(t, stores.Run{SessionID: "s2", RunID: "r2", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
		f.expire()
		exclusive := newExclusiveRecoveryRuntime()
		runs := &reclaimFailingRuns{MemoryRuns: f.runs}
		st, err := testBuild(
			WithStores(stores.Stores{SessionLog: f.log, Runs: runs, Checkpoints: f.cps, Journal: f.jnl}),
			WithRecoveryRuntime("agent", exclusive),
		)
		if err != nil {
			t.Fatal(err)
		}

		firstDone := make(chan error, 1)
		go func() { firstDone <- st.Recover(ctx, 1) }()
		<-exclusive.entered

		// The second sweep discovers r2 alone and blocks on the flow's
		// recovery gate before claiming it. Canceling it must return
		// without reclaiming r2's lease.
		secondCtx, cancel := context.WithCancel(ctx)
		probe := &waitContext{Context: secondCtx, waiting: make(chan struct{})}
		secondDone := make(chan error, 1)
		go func() { secondDone <- st.Recover(probe, 10) }()
		<-probe.waiting
		cancel()
		if err := <-secondDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled second sweep = %v, want context.Canceled", err)
		}
		if got := runs.attempts(); !slices.Equal(got, []string{"r1"}) {
			t.Fatalf("reclaim attempts after canceled second sweep = %v, want [r1]", got)
		}
		if got := runState(t, f.runs, "r2"); got != stores.Running {
			t.Fatalf("run r2 state after canceled sweep = %v, want Running", got)
		}

		// Releasing the step gate lets the first sweep finish r1, then a
		// retry finishes r2 without overlapping the shared runtime.
		close(exclusive.release)
		if err := <-firstDone; err != nil {
			t.Fatalf("first sweep: %v", err)
		}
		if got := runState(t, f.runs, "r1"); got != stores.Finished {
			t.Fatalf("run r1 state = %v, want Finished", got)
		}
		if err := st.Recover(ctx, 10); err != nil {
			t.Fatalf("retry sweep: %v", err)
		}
		if got := runState(t, f.runs, "r2"); got != stores.Finished {
			t.Fatalf("run r2 state = %v, want Finished", got)
		}
		if exclusive.overlap.Load() {
			t.Fatal("two re-drives entered the shared recovery runtime at once")
		}
		if got := exclusive.steps.Load(); got != 2 {
			t.Fatalf("runtime steps = %d, want 2", got)
		}
	})

	t.Run("recovery.pending-batch-not-double-charged", func(t *testing.T) {
		tick, expire := staleClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		cpOpts := []stores.MemoryCheckpointOption{
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
			stores.WithMemoryCheckpointRuns(runs),
		}
		note := &nrrNoteTool{}
		model := &nrrModel{}
		model.reset(nrrNote("placeholder"), nrrNote("c1"))
		rec := &branchRecorder{}
		limits := nativeConvLimits(1)
		log := &rejectFirstRunResultLog{
			MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			expire:           expire,
		}
		stack, err := testBuild(
			WithStores(stores.Stores{
				SessionLog:  log,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
			}),
			WithModels(model),
			WithNativeAgent(NativeSpec{
				Request:   FlowRequest{Name: "chat"},
				Profile:   "native",
				Tools:     []types.Tool{&idempotentNoteTool{nrrNoteTool: note}},
				ToolChain: rec.chain(limits),
				Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
				},
			}),
			WithLimits("chat", limits),
			WithRecoveryRuntime("chat", runtime.NewNative()),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		conv, err := NewNativeConversation(stack, "chat",
			WithConversationRuns(runs),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			WithConversationApprovalPolicy(nrrAllowPolicy{}),
		)
		if err != nil {
			t.Fatalf("new native conversation: %v", err)
		}

		const priorRunID = "prior-run"
		priorCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{SessionID: "s1", RunID: priorRunID, Flow: "chat"})
		priorAssistant := stampRuntimeRun(priorCtx, assistantCalls(nrrNote("c1")))
		priorResult := stampRuntimeRun(priorCtx, resultMsg(noteResult("c1")))
		seedNativeHistory(t, log, "s1", priorAssistant, priorResult)

		var sendErr error
		for _, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
			if err != nil {
				sendErr = err
			}
		}
		if !errors.Is(sendErr, errInjectedResultAppend) {
			t.Fatalf("Send err = %v, want the injected result-append failure", sendErr)
		}
		currentRunID, injected := log.injectedRun()
		if !injected || currentRunID == "" {
			t.Fatal("Send did not reach the active-run tool-result append")
		}
		if ran := note.ran(); !slices.Equal(ran, []string{"c1"}) {
			t.Fatalf("note executions after Send = %v, want the live idempotent invocation [c1]", ran)
		}
		if model.calls != 1 {
			t.Fatalf("model calls after Send = %d, want 1", model.calls)
		}
		row, err := runs.ByID(nrrCtx(), currentRunID)
		if err != nil {
			t.Fatalf("read stale run row: %v", err)
		}
		if row.State != stores.Running {
			t.Fatalf("run state after injected failure = %v, want stale Running", row.State)
		}
		if !slices.Equal(row.AdmittedCalls, []string{"c1"}) {
			t.Fatalf("admitted calls after injected failure = %v, want the original c1 admission", row.AdmittedCalls)
		}
		stale, err := runs.Stale(nrrCtx(), stores.LeaseTTL, 10)
		if err != nil {
			t.Fatalf("list stale runs: %v", err)
		}
		staleFound := false
		for _, s := range stale {
			if s.RunID == currentRunID {
				staleFound = true
				break
			}
		}
		if !staleFound {
			t.Fatal("injected failure left the run lease live, want the run stale")
		}

		history, err := log.Load(nrrCtx(), "s1")
		if err != nil {
			t.Fatalf("load history after Send: %v", err)
		}
		var priorCalls, currentCalls, priorResults, currentResults int
		for _, msg := range history.Messages {
			runID, _ := runtimeRunFromMessage(msg)
			for _, block := range msg.Blocks {
				switch b := block.(type) {
				case types.ToolUse:
					if b.ID != "c1" {
						continue
					}
					switch runID {
					case priorRunID:
						priorCalls++
					case currentRunID:
						currentCalls++
					}
				case types.ToolResult:
					if b.ID != "c1" {
						continue
					}
					switch runID {
					case priorRunID:
						priorResults++
					case currentRunID:
						currentResults++
					}
				}
			}
		}
		if priorCalls != 1 || currentCalls != 1 {
			t.Fatalf("stored c1 calls prior/current = %d/%d, want 1/1 with the stored run scope", priorCalls, currentCalls)
		}
		if priorResults != 1 {
			t.Fatalf("stored prior-run c1 results = %d, want the same-id prior history preserved", priorResults)
		}
		if currentResults != 0 {
			t.Fatalf("current-run c1 results = %d, want none before recovery", currentResults)
		}

		rec.mu.Lock()
		rec.consumed, rec.charged, rec.totals = 0, 0, nil
		rec.mu.Unlock()
		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover pending batch: %v", err)
		}
		if ran := note.ran(); !slices.Equal(ran, []string{"c1", "c1"}) {
			t.Fatalf("note executions = %v, want the prior idempotent invocation plus exactly one replay", ran)
		}
		if model.calls != 1 {
			t.Fatalf("model calls after recovery = %d, want 1: replay must not open a new model turn", model.calls)
		}
		rec.mu.Lock()
		consumed, charged := rec.consumed, rec.charged
		totals := append([]int(nil), rec.totals...)
		rec.mu.Unlock()
		if consumed != 1 || charged != 0 {
			t.Fatalf("limit step branches at replay: consumed=%d charged=%d totals=%v, want one prepaid ledger slot and zero per-call charges", consumed, charged, totals)
		}
		if !slices.Equal(totals, []int{1}) {
			t.Fatalf("ledger tool totals at replay = %v, want a single slot at 1", totals)
		}
		row, err = runs.ByID(nrrCtx(), currentRunID)
		if err != nil {
			t.Fatalf("read recovered run row: %v", err)
		}
		if row.State != stores.Finished {
			t.Fatalf("run state = %v, want Finished", row.State)
		}
		if !slices.Equal(row.AdmittedCalls, []string{"c1"}) {
			t.Fatalf("admitted calls after recovery = %v, want [c1] without a second admission", row.AdmittedCalls)
		}
		history, err = log.Load(nrrCtx(), "s1")
		if err != nil {
			t.Fatalf("load history after recovery: %v", err)
		}
		priorResults, currentResults = 0, 0
		var currentSucceeded bool
		for _, msg := range history.Messages {
			runID, _ := runtimeRunFromMessage(msg)
			for _, block := range msg.Blocks {
				res, ok := block.(types.ToolResult)
				if !ok || res.ID != "c1" {
					continue
				}
				switch runID {
				case priorRunID:
					priorResults++
				case currentRunID:
					currentResults++
					if res.Outcome == types.Succeeded {
						currentSucceeded = true
					}
				}
			}
		}
		if priorResults != 1 {
			t.Fatalf("stored prior-run c1 results = %d, want the same-id prior history unchanged", priorResults)
		}
		if currentResults != 1 || !currentSucceeded {
			t.Fatalf("current-run c1 results = %d succeeded=%v, want exactly one durable replay result", currentResults, currentSucceeded)
		}
	})
}
