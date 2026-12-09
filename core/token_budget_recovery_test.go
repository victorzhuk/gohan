package gohan

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func tokenBudgetStack(t *testing.T, model types.Model, st stores.Stores, events *stores.MemoryEventLog, extra ...Option) (*Stack, Conversation) {
	t.Helper()
	opts := []Option{
		WithStores(st),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   []types.Tool{&bookTool{}, &nrrNoteTool{}},
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	}
	stack, err := testBuild(append(opts, extra...)...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	conv, err := NewNativeConversation(stack, "chat",
		WithConversationRuns(st.Runs),
		WithConversationEventLog(events),
		WithConversationApprovalPolicy(nrrAllowPolicy{}),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return stack, conv
}

func TestTokenBudgetRecoveryScenarios(t *testing.T) {
	t.Run("limits.token-budget-recovery-seed", func(t *testing.T) {
		runs := stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)
		checkpoints := stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
			stores.WithMemoryCheckpointRuns(runs),
		)
		events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
		st := stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: checkpoints,
		}
		extra := []Option{
			WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{})),
			WithLimits("chat", tokenBudgetLimits(1000)),
		}

		first := gohantest.NewScriptedModel(
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			gohantest.ToolCall("book", map[string]string{"id": "c1"}).WithUsage(types.Usage{InputTokens: 900}),
		)
		_, conv := tokenBudgetStack(t, first, st, events, extra...)
		token := suspendToken(t, conv)

		cp, err := checkpoints.Peek(nrrCtx(), token)
		if err != nil {
			t.Fatalf("peek checkpoint: %v", err)
		}
		row, err := runs.ByID(nrrCtx(), cp.RunID)
		if err != nil {
			t.Fatalf("read run row: %v", err)
		}
		if row.State != stores.Suspended {
			t.Fatalf("run state = %v, want suspended", row.State)
		}
		if row.Tokens != 900 {
			t.Fatalf("persisted tokens = %d, want the settled 900", row.Tokens)
		}

		second := gohantest.NewScriptedModel(
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			gohantest.Text("done").WithUsage(types.Usage{InputTokens: 200}),
		)
		_, resumed := tokenBudgetStack(t, second, st, events, extra...)

		var resumeErr error
		for ev, err := range resumed.Resume(nrrCtx(), token, Approve()) {
			if err != nil {
				resumeErr = err
			}
			_ = ev
		}
		var over *types.LimitExceededError
		if !errors.As(resumeErr, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("resume err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", resumeErr)
		}
		if over.Value != 1100 {
			t.Fatalf("resume abort value = %g, want the seeded 900 plus 200", over.Value)
		}
	})
}

type chainSettleProbe struct {
	mu   sync.Mutex
	seen map[string][]int64
}

func newChainSettleProbe() *chainSettleProbe {
	return &chainSettleProbe{seen: map[string][]int64{}}
}

func (p *chainSettleProbe) middleware(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			flow := ""
			if ri, ok := types.RunInfoFrom(ctx); ok {
				flow = ri.Flow
			}
			// The settlement precedes an abort error, so the tally is
			// recorded before the error forwards and the drive stops.
			record := func() {
				if st, ok := chains.LimitsStateFrom(ctx); ok {
					p.mu.Lock()
					p.seen[flow] = append(p.seen[flow], st.TreeTokens())
					p.mu.Unlock()
				}
			}
			for chunk, err := range next(ctx, req) {
				if err != nil {
					record()
					if !yield(chunk, err) {
						return
					}
					return
				}
				if !yield(chunk, nil) {
					record()
					return
				}
			}
			record()
		}
	}
}

func TestTokenBudgetChainScenarios(t *testing.T) {
	t.Run("resumed_child_root_tally", func(t *testing.T) {
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.adopt = true
			o.usage = types.Usage{InputTokens: 300}
			o.rootLimits = func(l *types.RunLimits) { l.MaxTotalTokens = 1000 }
			o.outerOpts = append(o.outerOpts,
				WithModelMiddleware(limit.Limits(tokenBudgetLimits(1000), types.Pricing{})),
			)
		})
		_, err := h.midFlow.Invoke(nrrCtx(), chainReq{Ask: "book it"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want *SuspendError with token", err)
		}
		midCp := h.peek(t, susp.Token)
		leafCp := h.peek(t, midCp.Child)
		leafRow := h.runRow(t, leafCp.RunID)
		midRow := h.runRow(t, midCp.RunID)
		// Positive control: the leaf conversation borrowed the boundary
		// row the mid call started under the original root, rather than
		// rooting a tree of its own.
		if midRow.ParentRunID != "" || (midRow.RootRunID != "" && midRow.RootRunID != midRow.RunID) {
			t.Fatalf("mid row root=%q parent=%q, want the original root", midRow.RootRunID, midRow.ParentRunID)
		}
		if leafRow.ParentRunID != midRow.RunID || leafRow.RootRunID != midRow.RunID || leafRow.Depth != 1 {
			t.Fatalf("leaf row parent=%q root=%q depth=%d, want the boundary row %q as parent and root", leafRow.ParentRunID, leafRow.RootRunID, leafRow.Depth, midRow.RunID)
		}
		if leafRow.Tokens != 300 {
			t.Fatalf("leaf row tokens = %d, want its own prior usage 300", leafRow.Tokens)
		}
		if midRow.Tokens != 600 {
			t.Fatalf("mid row tokens = %d, want the mid and leaf charges 600", midRow.Tokens)
		}
		resumeErr := h.resumeOnce(t, "mid", susp.Token)
		var over *types.LimitExceededError
		if !errors.As(resumeErr, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("resume err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", resumeErr)
		}
		if over.Value != 1200 {
			t.Fatalf("resume abort value = %g, want the resumed tree 1200", over.Value)
		}
	})

	t.Run("recovery_propagates_once", func(t *testing.T) {
		probe := newChainSettleProbe()
		h := newChainHarness(t, 2, func(o *chainHarnessOpts) {
			o.adopt = true
			o.singleAsk = true
			o.usage = types.Usage{InputTokens: 300}
			o.outerOpts = append(o.outerOpts,
				WithModelMiddleware(probe.middleware),
				WithModelMiddleware(limit.Limits(tokenBudgetLimits(0), types.Pricing{})),
				WithRecoveryRuntime("root", runtime.NewNative()),
			)
		})
		rootTk := parityInvokeRoot(t, h)
		rootCp := h.peek(t, rootTk)
		if r := h.runRow(t, rootCp.RunID); r.Tokens != 900 {
			t.Fatalf("root row tokens = %d, want the three-level tally 900", r.Tokens)
		}
		parityConsume(t, h.stores.Checkpoints, rootTk, Approve())
		if err := h.convStack().Recover(nrrCtx(), 5); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if st := parityRunState(t, h.convStack(), rootCp.RunID); st != stores.Finished {
			t.Fatalf("root state = %v, want Finished", st)
		}
		want := map[string]int64{"leaf": 1200, "mid": 1500, "root": 1800}
		probe.mu.Lock()
		defer probe.mu.Unlock()
		for flow, total := range want {
			seen := probe.seen[flow]
			if len(seen) != 2 {
				t.Fatalf("%s settled %d times, want the initial drive and the recovery", flow, len(seen))
			}
			if seen[1] != total {
				t.Fatalf("%s recovery tally = %d, want %d", flow, seen[1], total)
			}
		}
	})

	t.Run("descendant_cap_inherits_root", func(t *testing.T) {
		probe := newChainSettleProbe()
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.adopt = true
			o.singleAsk = true
			o.usage = types.Usage{InputTokens: 400}
			o.rootLimits = func(l *types.RunLimits) { l.MaxTotalTokens = 1000 }
			o.outerOpts = append(o.outerOpts,
				WithModelMiddleware(probe.middleware),
				WithModelMiddleware(limit.Limits(tokenBudgetLimits(0), types.Pricing{})),
				// The leaf's local cap sits above the root's, so only the
				// inherited root bound can stop its resumed settlement.
				WithLimits("leaf", types.RunLimits{
					MaxTurns: 8, MaxToolCalls: 8, MaxWallClock: time.Minute,
					SoftRatio: 0.8, MaxDepth: 4, MaxParallelChildren: 2, MaxParallelTools: 2,
					MaxTotalTokens: 5000,
				}),
			)
		})
		_, err := h.midFlow.Invoke(nrrCtx(), chainReq{Ask: "book it"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want *SuspendError with token", err)
		}
		resumeErr := h.resumeOnce(t, "mid", susp.Token)
		var over *types.LimitExceededError
		if !errors.As(resumeErr, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("resume err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", resumeErr)
		}
		if over.Value != 1200 {
			t.Fatalf("resume abort value = %g, want the leaf's settled tree 1200 under the inherited root cap", over.Value)
		}
		probe.mu.Lock()
		defer probe.mu.Unlock()
		leaf := probe.seen["leaf"]
		if len(leaf) != 2 || leaf[1] != 1200 {
			t.Fatalf("leaf settlements = %v, want the descendant's own charge to cross the inherited cap at 1200", leaf)
		}
		if mid := probe.seen["mid"]; len(mid) != 1 {
			t.Fatalf("mid settlements = %v, want the descendant abort to stop the outer drive", mid)
		}
	})
}

func tokenBudgetStores(t *testing.T) (stores.Stores, *stores.MemoryRuns, *stores.MemoryCheckpoints) {
	t.Helper()
	memRuns := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	var runs stores.Runs = memRuns
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
	}
	if cr, ok := runs.(stores.CheckpointRuns); ok {
		cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
	}
	memCps := stores.NewMemoryCheckpoints(cpOpts...)
	st := stores.Stores{
		SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		Runs:        runs,
		Checkpoints: memCps,
	}
	return st, memRuns, memCps
}

func TestTokenBudgetWarningPersistence(t *testing.T) {
	st, memRuns, memCps := tokenBudgetStores(t)
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	named := tokenBudgetLimits(1000)
	// Three gated bookings park the run twice before the final text turn
	// settles: its charge takes the tree to 1050 and aborts.
	model := gohantest.NewScriptedModel(
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		gohantest.ToolCall("book", map[string]string{"id": "c1"}).WithUsage(types.Usage{InputTokens: 900}),
		gohantest.ToolCall("book", map[string]string{"id": "c2"}).WithUsage(types.Usage{InputTokens: 50}),
		gohantest.ToolCall("book", map[string]string{"id": "c3"}).WithUsage(types.Usage{InputTokens: 50}),
		gohantest.Text("done").WithUsage(types.Usage{InputTokens: 50}),
	)
	_, conv := tokenBudgetStack(t, model, st, events,
		WithModelMiddleware(limit.Limits(named, types.Pricing{})), WithLimits("chat", named))

	warnings := 0
	collect := func(phase string, seq iter.Seq2[Event, error], wantErr bool) ResumeToken {
		t.Helper()
		var next ResumeToken
		for ev, err := range seq {
			if err != nil {
				if !wantErr {
					t.Fatalf("%s err = %v, want suspension", phase, err)
				}
				var over *types.LimitExceededError
				if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" || over.Value != 1050 {
					t.Fatalf("%s err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1050}", phase, err)
				}
				return ""
			}
			switch e := ev.(type) {
			case types.LimitWarning:
				if e.Limit == "MaxTotalTokens" {
					warnings++
				}
			case types.Suspended:
				next = e.Token
			}
		}
		return next
	}

	token := collect("send", conv.Send(nrrCtx(), "s1", nlUser("book it")), false)
	if token == "" {
		t.Fatal("send produced no suspension token")
	}
	if warnings != 1 {
		t.Fatalf("send warnings = %d, want one at the 900 crossing", warnings)
	}
	cp, err := memCps.Peek(nrrCtx(), token)
	if err != nil {
		t.Fatalf("peek checkpoint: %v", err)
	}
	if r, err := memRuns.ByID(nrrCtx(), cp.RunID); err != nil {
		t.Fatalf("read run row: %v", err)
	} else if r.Tokens != 900 {
		t.Fatalf("row tokens = %d, want the warned tally 900", r.Tokens)
	}

	token2 := collect("resume1", conv.Resume(nrrCtx(), token, Approve()), false)
	if token2 == "" {
		t.Fatal("resume1 produced no suspension token")
	}
	if warnings != 1 {
		t.Fatalf("warnings after first resume = %d, want the tally restored, no duplicate", warnings)
	}
	cp, err = memCps.Peek(nrrCtx(), token2)
	if err != nil {
		t.Fatalf("peek checkpoint: %v", err)
	}
	if r, err := memRuns.ByID(nrrCtx(), cp.RunID); err != nil {
		t.Fatalf("read run row: %v", err)
	} else if r.Tokens != 950 {
		t.Fatalf("row tokens = %d, want the second suspension write 950", r.Tokens)
	}

	token3 := collect("resume2", conv.Resume(nrrCtx(), token2, Approve()), false)
	if token3 == "" {
		t.Fatal("resume2 produced no suspension token")
	}
	if warnings != 1 {
		t.Fatalf("warnings after second resume = %d, want no re-warn at 1000", warnings)
	}
	collect("resume3", conv.Resume(nrrCtx(), token3, Approve()), true)
	if warnings != 1 {
		t.Fatalf("warnings after abort = %d, want one across all four streams", warnings)
	}
}

func TestTokenBudgetSettledChildRecovery(t *testing.T) {
	t.Run("settled_child_spend_pinned_on_row", func(t *testing.T) {
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.adopt = true
			o.singleAsk = true
			o.usage = types.Usage{InputTokens: 300}
			o.rootLimits = func(l *types.RunLimits) { l.MaxTotalTokens = 1000 }
			o.outerOpts = append(o.outerOpts,
				WithModelMiddleware(limit.Limits(tokenBudgetLimits(1000), types.Pricing{})),
			)
		})
		_, err := h.midFlow.Invoke(nrrCtx(), chainReq{Ask: "book it"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want *SuspendError with token", err)
		}
		midCp := h.peek(t, susp.Token)
		if r := h.runRow(t, midCp.RunID); r.Tokens != 600 {
			t.Fatalf("mid row tokens = %d, want the suspend-time tree 600", r.Tokens)
		}

		// The crash left the decision consumed but undelivered: recovery
		// re-drives the parent, the child resumes and settles, and the
		// parent's next turn spends past the cap. The abort leaves the
		// settlement's pin on the row: without it the next seed restores
		// the stale suspend-time total and the parent can spend the
		// settled child's tokens again.
		parityConsume(t, h.stores.Checkpoints, susp.Token, Approve())
		recErr := h.convStack().Recover(nrrCtx(), 5)
		var over *types.LimitExceededError
		if recErr != nil && (!errors.As(recErr, &over) || over.Limit != "MaxTotalTokens") {
			t.Fatalf("recover err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", recErr)
		}
		if r := h.runRow(t, midCp.RunID); r.Tokens != 900 {
			t.Fatalf("mid row tokens = %d, want the settled child's tree 900 pinned on the row", r.Tokens)
		}
	})
}
