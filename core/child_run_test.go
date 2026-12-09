package gohan

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// wrappedRuns is a store whose dynamic value carries a nested interface
// field beside an uncomparable map, so eligibility checks that compare
// stores with bare interface equality would panic on it.
type wrappedRuns struct {
	stores.Runs
	tags map[string]int
}

func TestChildRelayablePayloads(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		ev   types.Event
		want bool
	}{
		{"max cost ratio", types.LimitWarning{Limit: "MaxCost", Ratio: 0.5}, true},
		{"another limit", types.LimitWarning{Limit: "MaxTurns", Ratio: 0.5}, true},
		{"token budget ratio", types.LimitWarning{Limit: "MaxTotalTokens", Ratio: 0.8}, true},
		{"nan ratio", types.LimitWarning{Limit: "MaxCost", Ratio: math.NaN()}, false},
		{"infinite ratio", types.LimitWarning{Limit: "MaxCost", Ratio: math.Inf(1)}, false},
		{"nan ratio on another limit", types.LimitWarning{Limit: "MaxTotalTokens", Ratio: math.NaN()}, false},
		{"infinite ratio on another limit", types.LimitWarning{Limit: "MaxTotalTokens", Ratio: math.Inf(1)}, false},
		{"child text", types.TextDelta{Delta: "child args secret"}, false},
		{"child done", types.Done{}, false},
	}
	for _, tc := range cases {
		if got := childRelayable(tc.ev); got != tc.want {
			t.Errorf("%s: childRelayable(%T) = %v, want %v", tc.name, tc.ev, got, tc.want)
		}
	}
}

func TestChildRunClaimIsSingleShot(t *testing.T) {
	t.Parallel()
	var relayed int
	cr := &childRun{sink: sinkFunc(func(context.Context, types.Event) { relayed++ })}
	if !cr.claim() {
		t.Fatal("first claim was refused")
	}
	if cr.claim() {
		t.Error("second claim succeeded: one call lends its run once")
	}
	warn := types.LimitWarning{Limit: "MaxCost", Ratio: 0.5}
	cr.relay(context.Background(), warn)
	// The relay itself refuses anything childRelayable rejects: a
	// token-bearing suspension and a terminal error never cross live.
	cr.relay(context.Background(), types.Suspended{Token: "tok"})
	cr.relay(context.Background(), types.TerminalError{})
	cr.close()
	cr.relay(context.Background(), warn)
	cr.relay(context.Background(), types.Suspended{Token: "tok"})
	if cr.claim() {
		t.Error("claim succeeded after the call returned")
	}
	if relayed != 1 {
		t.Errorf("relayed %d payloads, want only the one before close", relayed)
	}
}

func TestBranchSpendIsBranchLocal(t *testing.T) {
	t.Parallel()
	hub := chains.NewLimitsState()
	a, b := hub.Branch(), hub.Branch()
	ca := &childRun{branch: a}
	cb := &childRun{branch: b}

	// Both siblings charge while both calls are open: the shared tree
	// carries both amounts, each capability reports only its own branch.
	a.Charge(types.Usage{InputTokens: 2}, types.Pricing{Input: 0.01})
	b.Charge(types.Usage{InputTokens: 5}, types.Pricing{Input: 0.01})
	if got := ca.branchSpend(); math.Abs(got-0.02) > 1e-9 {
		t.Errorf("sibling A spend %v, want 0.02 free of B's charge", got)
	}
	if got := cb.branchSpend(); math.Abs(got-0.05) > 1e-9 {
		t.Errorf("sibling B spend %v, want 0.05 free of A's charge", got)
	}

	// A descendant branch attributes to its ancestor alone; the shared
	// tree keeps the whole spend.
	g := a.Branch()
	g.Charge(types.Usage{InputTokens: 1}, types.Pricing{Input: 0.01})
	if got := ca.branchSpend(); math.Abs(got-0.03) > 1e-9 {
		t.Errorf("A subtree spend %v, want 0.03 with the descendant charge", got)
	}
	if got := cb.branchSpend(); math.Abs(got-0.05) > 1e-9 {
		t.Errorf("B spend %v, want 0.05 despite the descendant charge", got)
	}
	if got := hub.TreeCost(); math.Abs(got-0.08) > 1e-9 {
		t.Errorf("tree cost %v, want the whole 0.08", got)
	}
}

func TestBorrowedRunsLeaveTheRowToTheirBoundary(t *testing.T) {
	t.Parallel()
	ctx := types.WithPrincipal(t.Context(), nrrOwner)
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	lease, err := runs.Start(ctx, stores.Run{SessionID: "s1", RunID: "run-1", Flow: "parent"}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	cr := &childRun{runs: runs, cell: newLeaseCell(lease)}
	borrowed := lentRuns{cr: cr}

	if _, err := borrowed.Start(ctx, stores.Run{SessionID: "s2", RunID: "run-2"}, stores.LeaseTTL); !errors.Is(err, errBorrowedRun) {
		t.Errorf("Start err = %v, want errBorrowedRun", err)
	}
	if _, err := borrowed.Resuming(ctx, "run-1", stores.LeaseTTL); !errors.Is(err, errBorrowedRun) {
		t.Errorf("Resuming err = %v, want errBorrowedRun", err)
	}
	if _, err := borrowed.Reclaim(ctx, stores.Run{RunID: "run-1"}, stores.LeaseTTL); !errors.Is(err, errBorrowedRun) {
		t.Errorf("Reclaim err = %v, want errBorrowedRun", err)
	}

	if err := runs.Signal(ctx, "run-1", stores.Signal{Kind: stores.SignalCancel}); err != nil {
		t.Fatalf("signal run: %v", err)
	}
	sigs, err := borrowed.Drain(ctx, stores.Lease{})
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(sigs) != 1 || sigs[0].Kind != stores.SignalCancel {
		t.Errorf("drained %+v under an empty caller lease, want the one cancel signal: the lease cell must fence Drain", sigs)
	}
	renewed, err := runs.Heartbeat(ctx, lease)
	if err != nil {
		t.Fatalf("renew lease: %v", err)
	}
	cr.cell.set(renewed)
	if got, err := borrowed.Heartbeat(ctx, stores.Lease{}); err != nil || got.RunID != renewed.RunID || got.Generation != renewed.Generation {
		t.Errorf("Heartbeat = %+v, %v, want the renewed lease %+v from the cell", got, err, renewed)
	}

	// The borrowed terminal write keeps the store's fences: a pending
	// steer refuses Finish exactly as a self-owned run refuses it, and the
	// metered spend lands on the row before the transition.
	if err := runs.Signal(ctx, "run-1", stores.Signal{Kind: stores.SignalSteer}); err != nil {
		t.Fatalf("steer run: %v", err)
	}
	branch := chains.NewLimitsState()
	cr.branch = branch
	if cost := branch.Charge(types.Usage{InputTokens: 100, OutputTokens: 100}, types.Pricing{Input: 0.001, Output: 0.001}); cost <= 0 {
		t.Fatalf("charge branch: cost %v", cost)
	}
	if err := borrowed.Finish(ctx, stores.Lease{}, stores.Finished, nil, ""); !errors.Is(err, types.ErrSignalsPending) {
		t.Errorf("finish with a pending steer: err %v, want ErrSignalsPending", err)
	}
	if cr.terminalWritten() {
		t.Error("terminal marked despite the refused finish")
	}
	sigs, err = borrowed.Drain(ctx, stores.Lease{})
	if err != nil || len(sigs) != 1 || sigs[0].Kind != stores.SignalSteer {
		t.Fatalf("drain = %+v, %v, want the pending steer", sigs, err)
	}
	if err := borrowed.Finish(ctx, stores.Lease{}, stores.Finished, nil, ""); err != nil {
		t.Errorf("finish after drain: %v, want nil", err)
	}
	if !cr.terminalWritten() {
		t.Error("borrowed finish left the terminal unmarked: the boundary would write the row again")
	}
	row, err := runs.ByID(ctx, "run-1")
	if err != nil {
		t.Fatalf("read run: %v", err)
	}
	if row.State != stores.Finished {
		t.Errorf("run state %v after the borrowed finish, want the exact terminal transition", row.State)
	}
	if row.Cost <= 0 || row.Cost != branch.SubtreeCost() {
		t.Errorf("run cost %v, want the branch spend %v recorded before the transition", row.Cost, branch.SubtreeCost())
	}

	// A borrowed suspend forwards while the row is live and parks the
	// token on the real row.
	lease2, err := runs.Start(ctx, stores.Run{SessionID: "s2", RunID: "run-2", Flow: "parent"}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start second run: %v", err)
	}
	cr2 := &childRun{runs: runs, cell: newLeaseCell(lease2)}
	if err := (lentRuns{cr: cr2}).Suspend(ctx, stores.Lease{}, "token"); err != nil {
		t.Errorf("suspend: %v, want nil", err)
	}
	if !cr2.terminalWritten() {
		t.Error("borrowed suspend left the terminal unmarked")
	}
	row2, err := runs.ByID(ctx, "run-2")
	if err != nil {
		t.Fatalf("read second run: %v", err)
	}
	if row2.State != stores.Suspended {
		t.Errorf("second run state %v, want Suspended", row2.State)
	}
	if token, terr := runs.SuspensionToken(ctx, "run-2"); terr != nil || token != "token" {
		t.Errorf("suspension token %q, %v, want token", token, terr)
	}
	// A second borrowed write after the row suspended is refused: the
	// prior success owns the terminal transition.
	if err := (lentRuns{cr: cr2}).Suspend(ctx, stores.Lease{}, "token-2"); !errors.Is(err, errBorrowedRun) {
		t.Errorf("suspend after the row suspended: err %v, want errBorrowedRun", err)
	}

	// A closed capability refuses both borrowed terminal writes on a live
	// row: the boundary already owns the row's close.
	lease3, err := runs.Start(ctx, stores.Run{SessionID: "s3", RunID: "run-3", Flow: "parent"}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start third run: %v", err)
	}
	cr3 := &childRun{runs: runs, cell: newLeaseCell(lease3)}
	cr3.close()
	if err := (lentRuns{cr: cr3}).Finish(ctx, stores.Lease{}, stores.Finished, nil, ""); !errors.Is(err, errBorrowedRun) {
		t.Errorf("finish after close: err %v, want errBorrowedRun", err)
	}
	if err := (lentRuns{cr: cr3}).Suspend(ctx, stores.Lease{}, "token-3"); !errors.Is(err, errBorrowedRun) {
		t.Errorf("suspend after close: err %v, want errBorrowedRun", err)
	}
	row3, err := runs.ByID(ctx, "run-3")
	if err != nil {
		t.Fatalf("read third run: %v", err)
	}
	if row3.State != stores.Running {
		t.Errorf("third run state %v after the refused writes, want Running", row3.State)
	}
}

func TestAdoptedChildRunEligibility(t *testing.T) {
	t.Parallel()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	stack := &Stack{}
	stack.stores.Runs = runs
	info := types.RunInfo{
		RunID:       "run-1",
		RootRunID:   "root-1",
		ParentRunID: "parent-1",
		SessionID:   "s1/child",
		Depth:       1,
		Mode:        types.Primary,
	}
	base := types.WithPrincipal(context.Background(), nrrOwner)
	base = types.WithRunInfo(base, info)
	conv := &conversation{stack: stack, runs: runs}

	newCap := func() (context.Context, *childRun) {
		cr := newChildRun(base, stack, info)
		return withChildRun(base, cr), cr
	}

	sendCtx, cr := newCap()
	if got := conv.adoptedChildRun(sendCtx, info.SessionID, ""); got != cr {
		t.Fatalf("eligible send adopted %v, want the capability in ctx", got)
	}
	if !cr.claimed {
		t.Error("eligible send left the claim unspent")
	}
	if conv.adoptedChildRun(sendCtx, info.SessionID, "") != nil {
		t.Error("second send adopted again: the claim must be single-use")
	}

	// Every refusal leaves the claim unspent, so a later qualifying send
	// inside the same call can still adopt.
	check := func(name string, c *conversation, mutate func(context.Context) context.Context, session, key string) {
		t.Helper()
		sendCtx, cr := newCap()
		if mutate != nil {
			sendCtx = mutate(sendCtx)
		}
		if got := c.adoptedChildRun(sendCtx, session, key); got != nil {
			t.Errorf("%s: send adopted the run, want refusal", name)
		}
		if !cr.claim() {
			t.Errorf("%s: refusal spent the single-use claim", name)
		}
	}

	forged := info
	forged.ParentRunID = ""
	check("forged parent", conv, func(c context.Context) context.Context { return types.WithRunInfo(c, forged) }, info.SessionID, "")

	rewrapped := info
	rewrapped.RootRunID = "other-root"
	check("foreign root", conv, func(c context.Context) context.Context { return types.WithRunInfo(c, rewrapped) }, info.SessionID, "")

	other := types.Principal{Tenant: "other", Subject: "other"}
	check("other principal", conv, func(c context.Context) context.Context { return types.WithPrincipal(c, other) }, info.SessionID, "")

	scoped := types.Principal{Tenant: nrrOwner.Tenant, Subject: nrrOwner.Subject, Scopes: []string{"session:read", "session:write"}}
	check("other scopes", conv, func(c context.Context) context.Context { return types.WithPrincipal(c, scoped) }, info.SessionID, "")

	// Adoption binds the minting scope set: a reordered copy of the same
	// set adopts, a changed set refuses, and the mint keeps its snapshot
	// when the caller mutates its slice afterwards.
	scopeMint := types.Principal{Tenant: nrrOwner.Tenant, Subject: nrrOwner.Subject, Scopes: []string{"session:read", "session:write"}}
	mintCtx := types.WithRunInfo(types.WithPrincipal(context.Background(), scopeMint), info)
	crScope := newChildRun(mintCtx, stack, info)
	reordered := types.Principal{Tenant: nrrOwner.Tenant, Subject: nrrOwner.Subject, Scopes: []string{"session:write", "session:read"}}
	if got := conv.adoptedChildRun(withChildRun(types.WithPrincipal(mintCtx, reordered), crScope), info.SessionID, ""); got != crScope {
		t.Error("reordered copy of the minted scope set refused adoption")
	}
	widened := types.Principal{Tenant: nrrOwner.Tenant, Subject: nrrOwner.Subject, Scopes: []string{"session:write", "session:read", "session:hold"}}
	if got := conv.adoptedChildRun(withChildRun(types.WithPrincipal(mintCtx, widened), newChildRun(mintCtx, stack, info)), info.SessionID, ""); got != nil {
		t.Error("widened scope set adopted the run")
	}
	snap := []string{"session:read"}
	snapMint := newChildRun(types.WithRunInfo(types.WithPrincipal(context.Background(), types.Principal{Tenant: nrrOwner.Tenant, Subject: nrrOwner.Subject, Scopes: snap}), info), stack, info)
	snap[0] = "session:control"
	if len(snapMint.principal.Scopes) != 1 || snapMint.principal.Scopes[0] != "session:read" {
		t.Errorf("minted scopes %v: want the snapshot [session:read] despite the caller's mutation", snapMint.principal.Scopes)
	}

	check("other session", conv, nil, "s1/other", "")
	check("idempotency key", conv, nil, info.SessionID, "op-1")

	wrongStack := &Stack{}
	wrongStack.stores.Runs = runs
	check("other stack", &conversation{stack: wrongStack, runs: runs}, nil, info.SessionID, "")
	check("other store", &conversation{stack: stack, runs: stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))}, nil, info.SessionID, "")

	// A store whose dynamic value carries a nested interface value is
	// refused without panicking the eligibility check.
	wrapped := wrappedRuns{Runs: runs, tags: map[string]int{"k": 1}}
	check("uncomparable store", &conversation{stack: stack, runs: wrapped}, nil, info.SessionID, "")
	if sameStore(wrapped, wrapped) {
		t.Error("sameStore matched two uncomparable store values")
	}
	if !sameStore(runs, runs) {
		t.Error("sameStore refused the identical store")
	}

	check("detached", &conversation{stack: stack, runs: runs, detached: true}, nil, info.SessionID, "")
	check("shadow", &conversation{stack: stack, runs: runs, shadow: true}, nil, info.SessionID, "")

	sendCtx, closed := newCap()
	closed.close()
	if got := conv.adoptedChildRun(sendCtx, info.SessionID, ""); got != nil {
		t.Error("closed capability still adopted")
	}
	if closed.claimed {
		t.Error("refusal after close spent the claim")
	}
}

func TestLifecycleRunsBindsBorrowedStore(t *testing.T) {
	t.Parallel()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	cr := &childRun{runs: runs, cell: newLeaseCell(stores.Lease{RunID: "run-1"})}
	adoptedCtx := withAdoptedRun(context.Background(), cr)
	lc := NewLifecycle(lifecycleRuns(adoptedCtx, runs, stores.Lease{RunID: "run-1"}))
	if _, ok := lc.runs.(lentRuns); !ok {
		t.Errorf("adopted lifecycle store %T, want lentRuns", lc.runs)
	}
	if lc.lease.RunID != "run-1" {
		t.Errorf("adopted lifecycle lease %q, want run-1", lc.lease.RunID)
	}
	plain := NewLifecycle(lifecycleRuns(context.Background(), runs, stores.Lease{RunID: "run-2"}))
	if plain.runs != runs {
		t.Errorf("plain lifecycle store %T, want the real store", plain.runs)
	}
	if plain.lease.RunID != "run-2" {
		t.Errorf("plain lifecycle lease %q, want run-2", plain.lease.RunID)
	}
}

func TestSubflowHeartbeatJoinsBeforeFallback(t *testing.T) {
	t.Parallel()
	ctx := types.WithPrincipal(t.Context(), nrrOwner)
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	lease, err := runs.Start(ctx, stores.Run{SessionID: "s1", RunID: "run-1", Flow: "parent"}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	cell := newLeaseCell(lease)
	stop := startLeaseHeartbeat(ctx, runs, nil, lease, "s1", cell)
	stop()

	// The joined worker left the lease held, so the boundary's fallback
	// transition goes through on the cell's lease.
	if _, err := runs.Heartbeat(ctx, cell.get()); err != nil {
		t.Errorf("heartbeat after join: %v, want nil", err)
	}
	row, err := runs.ByID(ctx, "run-1")
	if err != nil {
		t.Fatalf("read run: %v", err)
	}
	if row.State != stores.Running {
		t.Errorf("run state %v after the join, want Running until the fallback writes", row.State)
	}
	if err := runs.Finish(ctx, cell.get(), stores.Failed, nil, ""); err != nil {
		t.Errorf("fallback finish: %v, want nil", err)
	}
}
