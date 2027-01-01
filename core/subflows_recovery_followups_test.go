package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

// failSiblingResultLog fails only the append carrying the named sibling
// result, leaving every other append and load intact.
type failSiblingResultLog struct {
	*stores.MemorySessionLog
	callID string
	err    error

	mu      sync.Mutex
	session string
}

func (l *failSiblingResultLog) Append(ctx context.Context, sessionID string, expected int64, msgs ...types.Message) (int64, error) {
	l.mu.Lock()
	l.session = sessionID
	l.mu.Unlock()
	for _, msg := range msgs {
		for _, b := range msg.Blocks {
			if tr, ok := b.(types.ToolResult); ok && tr.ID == l.callID {
				return 0, l.err
			}
		}
	}
	return l.MemorySessionLog.Append(ctx, sessionID, expected, msgs...)
}

func (l *failSiblingResultLog) sessionID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.session
}

func TestSubflowsRecoveryFollowups(t *testing.T) {
	ctx := nrrCtx()

	t.Run("subflows.dual-child-suspension-settled", func(t *testing.T) {
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.midSteps = []types.ToolUse{
				{ID: "m1", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
				{ID: "m2", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
			}
			o.midBatch = true
		})
		_, err := h.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want a suspension with a token; leaf ran %v", err, h.leaf.ran())
		}
		midCp := h.peek(t, susp.Token)
		_, st, derr := decodeCheckpoint(midCp, runtime.NewNative(), "mid")
		if derr != nil {
			t.Fatalf("decode middle checkpoint: %v", derr)
		}
		rec, rerr := decodeNativeBackend(st)
		if rerr != nil {
			t.Fatalf("decode driver record: %v", rerr)
		}
		if rec.Driver == nil || rec.Driver.Batch == nil {
			t.Fatalf("driver record = %+v, want a batch continuation", rec.Driver)
		}
		batch := rec.Driver.Batch
		if batch.SuspendedCall != "m1" {
			t.Fatalf("suspended call = %q, want m1", batch.SuspendedCall)
		}
		if len(batch.Results) != 2 || batch.Results[0].ID != "" || batch.Results[1].ID != "" {
			t.Fatalf("batch results = %+v, want both parked slots unresolved", batch.Results)
		}
		if len(batch.ChildTokens) != 2 {
			t.Fatalf("child token bindings = %v, want both parked children bound", batch.ChildTokens)
		}
		tok1, tok2 := batch.ChildTokens["m1"], batch.ChildTokens["m2"]
		if tok1 == "" || tok2 == "" || tok1 == tok2 {
			t.Fatalf("child tokens m1=%q m2=%q, want two distinct tokens", tok1, tok2)
		}
		if midCp.Child != tok1 {
			t.Fatalf("checkpoint child token = %q, want bound head token %q", midCp.Child, tok1)
		}
		if len(st.Pending) != 2 || st.Pending[0].ID != "m1" || st.Pending[1].ID != "m2" {
			t.Fatalf("pending queue = %+v, want m1 then m2", st.Pending)
		}
		childRuns := map[string]string{}
		for id, tok := range batch.ChildTokens {
			childCp := h.peek(t, tok)
			if row := h.runRow(t, childCp.RunID); row.State != stores.Suspended {
				t.Fatalf("child %s run state = %v, want Suspended", id, row.State)
			}
			childRuns[id] = childCp.RunID
		}
		hst, herr := h.loadSession(t, midCp.SessionID)
		if herr != nil {
			t.Fatalf("load middle session: %v", herr)
		}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok {
					t.Fatalf("middle session parked a result %q (%v), want none before settlement", tr.ID, tr.Outcome)
				}
			}
		}
		out, finalSusp, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), susp.Token, Approve()))
		if finalSusp != nil || !done || out != "mid done" {
			t.Fatalf("resume out=%q susp=%v done=%v, want mid done", out, finalSusp, done)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book", "book"}) {
			t.Fatalf("leaf executions = %v, want both parked children run once", ran)
		}
		for id, runID := range childRuns {
			if row := h.runRow(t, runID); row.State != stores.Finished {
				t.Fatalf("child %s run state = %v, want Finished", id, row.State)
			}
		}
		if row := h.runRow(t, midCp.RunID); row.State != stores.Finished {
			t.Fatalf("middle run state = %v, want Finished", row.State)
		}
		hst, herr = h.loadSession(t, midCp.SessionID)
		if herr != nil {
			t.Fatalf("load middle session after resume: %v", herr)
		}
		results := map[string]int{}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok {
					results[tr.ID]++
					if tr.Outcome != types.Succeeded {
						t.Fatalf("result %s outcome = %v, want Succeeded", tr.ID, tr.Outcome)
					}
				}
			}
		}
		if results["m1"] != 1 || results["m2"] != 1 || len(results) != 2 {
			t.Fatalf("middle session results = %v, want exactly one settled result per parked child", results)
		}
		var gotIDs []string
		for _, tr := range h.midModel.lastResults() {
			gotIDs = append(gotIDs, tr.ID)
		}
		slices.Sort(gotIDs)
		if !slices.Equal(gotIDs, []string{"m1", "m2"}) {
			t.Fatalf("middle model received results %v, want m1 and m2", gotIDs)
		}
	})

	t.Run("subflows.sibling-append-failure-surfaced", func(t *testing.T) {
		injected := errors.New("injected sibling result append failure")
		wrapped := &failSiblingResultLog{callID: "s1", err: injected}
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.midSteps = []types.ToolUse{
				{ID: "s1", Name: "sibling_leaf", Args: jsontext.Value(`{"ask":"side"}`)},
				{ID: "m1", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
			}
			o.midBatch = true
			o.midTools = []types.Tool{&chainSiblingTool{}}
			o.logWrap = func(log stores.SessionLog) stores.SessionLog {
				wrapped.MemorySessionLog = log.(*stores.MemorySessionLog)
				return wrapped
			}
		})
		_, err := h.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		if !errors.Is(err, injected) {
			t.Fatalf("invoke err = %v, want the sibling append failure surfaced", err)
		}
		if susp, ok := errors.AsType[*types.SuspendError](err); ok {
			t.Fatalf("invoke err carries a suspension %+v despite the append failure", susp)
		}
		sess := wrapped.sessionID()
		if sess == "" {
			t.Fatal("failing log observed no session append")
		}
		lister, ok := h.stores.Runs.(interface {
			SessionRuns(context.Context, string) ([]stores.Run, error)
		})
		if !ok {
			t.Fatal("runs store carries no SessionRuns lister")
		}
		rows, rerr := lister.SessionRuns(nrrCtx(), sess)
		if rerr != nil || len(rows) != 1 {
			t.Fatalf("session runs = %+v err=%v, want one failed run", rows, rerr)
		}
		if rows[0].State != stores.Failed {
			t.Fatalf("middle run state = %v, want Failed so no parent suspension is persisted", rows[0].State)
		}
		if _, _, perr := h.cps.PendingInput(nrrCtx(), rows[0].RunID); !errors.Is(perr, stores.ErrCheckpointNotFound) {
			t.Fatalf("checkpoint after append failure = %v, want no parent suspension saved", perr)
		}
		hst, herr := h.loadSession(t, sess)
		if herr != nil {
			t.Fatalf("load middle session: %v", herr)
		}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok && tr.ID == "s1" {
					t.Fatalf("failed sibling append left result %q in the session", tr.ID)
				}
			}
		}

		// A multi-call checkpoint must carry its slot binding; an
		// unbound multi-call record is refused rather than guessed.
		calls := []types.ToolUse{
			{ID: "m1", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
			{ID: "m2", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
		}
		results := make([]types.ToolResult, len(calls))
		unbound := runtime.State{
			Pending: []types.ToolUse{calls[0]},
			Backend: mustBackend(t, nativeBackend{
				Phase: "batch",
				Driver: &nativeProgress{
					Version:   nativeProgressVersion,
					ToolCalls: 2,
					Batch:     &nativeBatchContinuation{Calls: calls, Results: results},
				},
			}),
		}
		if _, err := chainResumeHead(&unbound); !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("unbound multi-call head err = %v, want ErrCheckpointIncompatible", err)
		}
		bound := runtime.State{
			Pending: []types.ToolUse{calls[1], calls[0]},
			Backend: mustBackend(t, nativeBackend{
				Phase: "batch",
				Driver: &nativeProgress{
					Version:   nativeProgressVersion,
					ToolCalls: 2,
					Batch:     &nativeBatchContinuation{Calls: calls, Results: results, SuspendedCall: "m2"},
				},
			}),
		}
		head, herr := chainResumeHead(&bound)
		if herr != nil || head.ID != "m2" {
			t.Fatalf("bound multi-call head = %+v err=%v, want m2", head, herr)
		}
	})

	t.Run("subflows.nested-resume-cost-lineage", func(t *testing.T) {
		h := newChainHarness(t, 2, func(o *chainHarnessOpts) {
			o.adopt = true
			o.usage = types.Usage{InputTokens: 5}
			o.outerOpts = append(o.outerOpts,
				WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{Input: 0.01})),
			)
		})
		out, err := h.rootFlow.Invoke(ctx, chainReq{Ask: "go"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("invoke err = %v out = %q leafRan = %v", err, out, h.leaf.ran())
		}
		rootCp1 := h.peek(t, susp.Token)
		midCp1 := h.peek(t, rootCp1.Child)
		leafCp1 := h.peek(t, midCp1.Child)
		midFirst := h.runRow(t, midCp1.RunID)
		leafFirst := h.runRow(t, leafCp1.RunID)
		_, rSusp, _ := chainStream(t, h.conv(t, "root").Resume(nrrCtx(), susp.Token, Approve()))
		if rSusp == nil || rSusp.Token == "" {
			t.Fatal("first resume surfaced no suspension")
		}
		rootCp2 := h.peek(t, rSusp.Token)
		midCp2 := h.peek(t, rootCp2.Child)
		leafCp2 := h.peek(t, midCp2.Child)
		midSecond := h.runRow(t, midCp2.RunID)
		leafSecond := h.runRow(t, leafCp2.RunID)
		midDelta := midSecond.Cost - midFirst.Cost
		leafDelta := leafSecond.Cost - leafFirst.Cost
		if midDelta <= 0 || leafDelta <= 0 {
			t.Fatalf("post-resume spend mid=%v leaf=%v, want both positive", midDelta, leafDelta)
		}
		if math.Abs(midDelta-leafDelta) > 1e-9 {
			t.Fatalf("mid post-resume spend = %v, want leaf post-resume spend %v without the restored seed", midDelta, leafDelta)
		}
		env, _, derr := decodeCheckpoint(midCp2, runtime.NewNative(), "mid")
		if derr != nil {
			t.Fatalf("decode middle checkpoint: %v", derr)
		}
		if env.RowCost == nil {
			t.Fatal("middle checkpoint row cost is nil")
		}
		if math.Abs(*env.RowCost-midSecond.Cost) > 1e-9 {
			t.Fatalf("middle checkpoint row cost = %v, want persisted run row cost %v", *env.RowCost, midSecond.Cost)
		}
		if finalOut := h.mustResumeAndComplete(t, "root", rSusp.Token); finalOut != "root done" {
			t.Fatalf("root out = %q, want root done", finalOut)
		}
	})
}

func (h *chainHarness) loadSession(t *testing.T, sessionID string) (stores.History, error) {
	t.Helper()
	log, ok := h.stores.SessionLog.(interface {
		Load(context.Context, string) (stores.History, error)
	})
	if !ok {
		return stores.History{}, errors.New("session log carries no Load")
	}
	return log.Load(nrrCtx(), sessionID)
}

func mustBackend(t *testing.T, b nativeBackend) []byte {
	t.Helper()
	enc, err := encodeNativeBackend(b)
	if err != nil {
		t.Fatalf("encode driver record: %v", err)
	}
	return []byte(enc)
}
