package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// branchRecorder mirrors the shipped preset tool-limit step's budget core
// and records which branch each governed execution took: consuming a
// reserved batch slot or charging the call against the run ledger.
type branchRecorder struct {
	mu       sync.Mutex
	consumed int
	charged  int
	totals   []int
}

func (r *branchRecorder) chain(limits types.RunLimits) chains.ToolChain {
	return chains.ToolChain{{
		Name: "limits", Kind: chains.KindLimit,
		Use: func(next chains.ToolFunc) chains.ToolFunc {
			return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
				if st, ok := chains.LimitsStateFrom(ctx); ok {
					r.mu.Lock()
					r.totals = append(r.totals, st.Snapshot().ToolUses)
					r.mu.Unlock()
					if st.ConsumeReservation(ctx) {
						r.mu.Lock()
						r.consumed++
						r.mu.Unlock()
						return next(ctx, call)
					}
					if _, err := st.ChargeToolCall(limits, time.Now()); err != nil {
						return types.ToolResult{}, err
					}
					r.mu.Lock()
					r.charged++
					r.mu.Unlock()
				}
				return next(ctx, call)
			}
		},
	}}
}

func integrityResume(t *testing.T, conv Conversation, token ResumeToken, in stores.ResumeInput) (types.Suspended, bool, error) {
	t.Helper()
	var susp types.Suspended
	done := false
	var lastErr error
	for ev, err := range conv.Resume(nrrCtx(), token, in) {
		if err != nil {
			lastErr = err
		}
		if s, ok := ev.(types.Suspended); ok {
			susp = s
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	return susp, done, lastErr
}

// TestNativeSettledAsksStayPrepaidAcrossResumes drives a two-ask batch to
// settlement across two resumes and then a follow-up read-only call inside
// the same re-entered drive: both asks were admitted when the batch first
// reserved, so replaying them consumes prepaid slots and the ledger's
// cumulative admitted total stays at the true call count.
func TestNativeSettledAsksStayPrepaidAcrossResumes(t *testing.T) {
	model := &batchSeqModel{steps: [][]types.ToolUse{
		{nrrBook("c1"), nrrBook("c2")},
		{nrrNote("n1")},
	}}
	book := &bookTool{}
	note := &nrrNoteTool{}
	limits := nativeConvLimits(3)
	rec := &branchRecorder{}
	stack, conv := integrityStack(t, model, rec.chain(limits),
		[]Option{WithLimits("chat", limits)},
		book, note)

	token := suspendToken(t, conv)
	conv2 := seqResumeConversation(t, stack)
	next, done, firstErr := integrityResume(t, conv2, token, Approve())
	if firstErr != nil {
		t.Fatalf("first approval: %v", firstErr)
	}
	if done || next.Token == "" {
		t.Fatalf("first approval: done=%v token=%q, want a follow-up suspension for the queued c2", done, next.Token)
	}
	_, _, secondErr := integrityResume(t, conv2, next.Token, Approve())

	rec.mu.Lock()
	consumed, charged := rec.consumed, rec.charged
	totals := append([]int(nil), rec.totals...)
	rec.mu.Unlock()
	if charged != 0 || consumed != 3 {
		t.Fatalf("limit step branches: consumed=%d charged=%d totals=%v, want every governed execution on a prepaid slot (consumed 3: two settled asks + one follow-up call; charged 0)", consumed, charged, totals)
	}
	if len(totals) == 0 || totals[len(totals)-1] != 3 {
		t.Fatalf("ledger tool totals at executions = %v, want the follow-up call admitted at the exact cumulative total 3", totals)
	}
	if secondErr != nil {
		t.Fatalf("second approval: %v; want the settled asks to stay prepaid so the follow-up batch fits MaxToolCalls", secondErr)
	}
	if ran := book.ran(); len(ran) != 2 || ran[0] != "c1" || ran[1] != "c2" {
		t.Fatalf("book executions = %v, want [c1 c2] exactly once each", ran)
	}
	if ran := note.ran(); len(ran) != 1 || ran[0] != "n1" {
		t.Fatalf("note executions = %v, want the follow-up call admitted once", ran)
	}
}

// boomTool is a read-only tool whose execution fails with a control error,
// so the failure escapes the governed call path and aborts the batch
// instead of rendering as an ordinary tool result.
type boomTool struct{}

func (boomTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "boom", Effect: types.ReadOnly}
}

func (boomTool) Call(context.Context, jsontext.Value) (types.ToolResult, error) {
	return types.ToolResult{}, &types.AbortError{Reason: "simulated mid-batch failure"}
}

func integrityStack(t *testing.T, model types.Model, chain chains.ToolChain, extra []Option, tools ...types.Tool) (*Stack, Conversation) {
	t.Helper()
	var runs stores.Runs = stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
	}
	if cr, ok := runs.(stores.CheckpointRuns); ok {
		cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
	}
	stack, err := testBuild(
		WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
		}),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request:   FlowRequest{Name: "chat"},
			Profile:   "native",
			Tools:     tools,
			ToolChain: chain,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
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
	return stack, conv
}

// TestNativeBatchAbortAppendsClosedToolResults aborts a two-call batch on
// the second call's execution failure: the assistant message already
// carries both tool_use blocks, so history must close with the settled
// first result plus a not_executed result for the failed call before the
// error surfaces.
func TestNativeBatchAbortAppendsClosedToolResults(t *testing.T) {
	model := &batchSeqModel{steps: [][]types.ToolUse{{
		nrrNote("n1"),
		{ID: "n2", Name: "boom", Args: jsontext.Value(`{"id":"n2"}`)},
	}}}
	stack, conv := integrityStack(t, model, nil, nil, &nrrNoteTool{}, boomTool{})

	var sendErr error
	for _, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
		if err != nil {
			sendErr = err
		}
	}
	var abort *types.AbortError
	if !errors.As(sendErr, &abort) {
		t.Fatalf("Send err = %v, want the mid-batch failure to propagate", sendErr)
	}

	h, err := stack.stores.SessionLog.Load(nrrCtx(), "s1")
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	seen := map[string]types.ToolResult{}
	for _, msg := range h.Messages {
		for _, b := range msg.Blocks {
			if res, ok := b.(types.ToolResult); ok {
				seen[res.ID] = res
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("tool results in history = %d (%v), want one model-visible result per call id n1 and n2", len(seen), seen)
	}
	if res := seen["n1"]; res.Outcome != types.Succeeded {
		t.Fatalf("n1 result = %+v, want the settled success", res)
	}
	res := seen["n2"]
	if res.Outcome != types.Failed || res.Error == nil || res.Error.Kind != types.Permanent ||
		res.Error.Message != runtime.NotExecutedPrefix+"gohan: run aborted: simulated mid-batch failure" {
		t.Fatalf("n2 result = %+v, want one permanent not_executed result", res)
	}
}
