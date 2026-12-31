package gohan

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"slices"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// parityPairModel scripts the edit fixture: one batch of three gated
// calls, so the re-ask suspension carries the settled sibling slot (b1),
// the active ask (b2), and the queue tail (b3).
type parityPairModel struct{}

func (m *parityPairModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}
}

func (m *parityPairModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		answered := 0
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if _, ok := b.(types.ToolResult); ok {
					answered++
				}
			}
		}
		switch answered {
		case 0:
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "b1", Name: "book", Args: jsontext.Value(`{"id":"b1"}`)}}, nil)
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "b2", Name: "book", Args: jsontext.Value(`{"id":"b2"}`)}}, nil)
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "b3", Name: "book", Args: jsontext.Value(`{"id":"b3"}`)}}, nil)
			yield(types.ModelChunk{Finish: types.FinishToolUse}, nil)
		default:
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
			yield(types.ModelChunk{Finish: types.FinishStop}, nil)
		}
	}
}

// newParityHarness builds the depth-2 chain with an explicit recovery
// runtime for the root flow, whose run the sweep reclaims. This tree does
// not derive native recovery yet, so mid and leaf keep driving through
// their own live conversations.
func newParityHarness(t *testing.T) *chainHarness {
	t.Helper()
	return newChainHarness(t, 2, func(o *chainHarnessOpts) {
		o.outerOpts = append(o.outerOpts, WithRecoveryRuntime("root", runtime.NewNative()))
	})
}

func parityInvokeRoot(t *testing.T, h *chainHarness) ResumeToken {
	t.Helper()
	_, err := h.rootFlow.Invoke(nrrCtx(), chainReq{Ask: "go"})
	var susp *types.SuspendError
	if !errors.As(err, &susp) {
		t.Fatalf("root invoke err = %v, want SuspendError", err)
	}
	if susp.Token == "" {
		t.Fatal("root suspension token is empty")
	}
	return susp.Token
}

func parityConsume(t *testing.T, cps stores.Checkpoints, tok ResumeToken, in stores.ResumeInput) {
	t.Helper()
	if _, err := cps.Consume(context.Background(), tok, in); err != nil {
		t.Fatalf("consume checkpoint token %s: %v", tok, err)
	}
}

func paritySuspensionToken(t *testing.T, runs stores.Runs, runID string) ResumeToken {
	t.Helper()
	cr, ok := runs.(stores.CheckpointRuns)
	if !ok {
		t.Fatal("runs store cannot report the current suspension token")
	}
	tok, err := cr.SuspensionToken(context.Background(), runID)
	if err != nil {
		t.Fatalf("suspension token for run %s: %v", runID, err)
	}
	return tok
}

func parityRunState(t *testing.T, s *Stack, runID string) stores.RunState {
	t.Helper()
	run, ok, err := s.runByID(context.Background(), runID)
	if err != nil || !ok {
		t.Fatalf("read run %s: ok=%v err=%v", runID, ok, err)
	}
	return run.State
}

func parityResults(t *testing.T, log stores.SessionLog, session string) []types.ToolResult {
	t.Helper()
	ctx := types.WithPrincipal(context.Background(), nrrOwner)
	hist, err := log.Load(ctx, session)
	if err != nil {
		t.Fatalf("load session %s: %v", session, err)
	}
	var res []types.ToolResult
	for _, msg := range hist.Messages {
		for _, b := range msg.Blocks {
			if tr, ok := b.(types.ToolResult); ok {
				res = append(res, tr)
			}
		}
	}
	return res
}

func parityPeek(t *testing.T, cps stores.Checkpoints, tok ResumeToken) stores.Checkpoint {
	t.Helper()
	resumer, ok := cps.(stores.CheckpointResumer)
	if !ok {
		t.Fatal("checkpoints store cannot inspect tokens")
	}
	cp, err := resumer.Peek(context.Background(), tok)
	if err != nil {
		t.Fatalf("peek checkpoint: %v", err)
	}
	return cp
}

func TestRecoveryChainParity(t *testing.T) {
	t.Run("recovery.chained-decision-routes-to-child", func(t *testing.T) {
		h := newParityHarness(t)
		rootTk := parityInvokeRoot(t, h)
		rootCp := h.peek(t, rootTk)
		if rootCp.Child == "" {
			t.Fatal("root checkpoint carries no child token")
		}
		runID := rootCp.RunID

		// Crash window: the client consumed the root decision and died
		// before the resume lease. Recovery must route the decision to the
		// child flow, not settle the parent call from the raw delivery.
		parityConsume(t, h.stores.Checkpoints, rootTk, Approve())
		if err := h.convStack().Recover(nrrCtx(), 5); err != nil {
			t.Fatalf("first recover: %v", err)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions after first recover = %v, want [book]", ran)
		}

		// The leaf's second ask re-suspends the whole chain; the next
		// recorded decision completes it.
		tok2 := paritySuspensionToken(t, h.stores.Runs, runID)
		if tok2 == "" || tok2 == rootTk {
			t.Fatalf("re-suspension token = %q, want a fresh token", tok2)
		}
		parityConsume(t, h.stores.Checkpoints, tok2, Approve())
		if err := h.convStack().Recover(nrrCtx(), 5); err != nil {
			t.Fatalf("second recover: %v", err)
		}

		if state := parityRunState(t, h.convStack(), runID); state != stores.Finished {
			t.Fatalf("root run state = %v, want Finished", state)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book", "confirm"}) {
			t.Fatalf("leaf executions = %v, want [book confirm] once each", ran)
		}
		res := parityResults(t, h.stores.SessionLog, rootCp.SessionID)
		if len(res) != 1 {
			t.Fatalf("root session carries %d results, want exactly one settlement", len(res))
		}
		if res[0].ID != "r1" || res[0].Outcome != types.Succeeded {
			t.Fatalf("settlement = %+v, want a succeeded result for call r1", res[0])
		}
		txt, ok := res[0].Content[0].(types.Text)
		if !ok || txt.Text != `"mid done"` {
			t.Fatalf("settlement content = %v, want the child outcome %q rather than the raw delivery", res[0].Content, `"mid done"`)
		}
	})

	t.Run("recovery.chained-edit-head-only", func(t *testing.T) {
		runs := stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(types.RunInfoFrom),
		)
		cpOpts := []stores.MemoryCheckpointOption{
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		}
		if cr, ok := any(runs).(stores.CheckpointRuns); ok {
			cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
		}
		book := &bookTool{}
		stack, err := testBuild(
			WithStores(stores.Stores{
				SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
			}),
			WithModels(&parityPairModel{}),
			WithNativeAgent(NativeSpec{
				Request:  FlowRequest{Name: "chat"},
				Profile:  "native",
				Tools:    []types.Tool{book},
				Assemble: chainAssemble,
			}),
			WithRecoveryRuntime("chat", runtime.NewNative()),
			WithApprovalPolicySource(nrrAllowPolicy{}),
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
			t.Fatalf("new conversation: %v", err)
		}

		var tk1 ResumeToken
		for ev, serr := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
			if serr != nil {
				t.Fatalf("send: %v", serr)
			}
			if s, ok := ev.(types.Suspended); ok {
				tk1 = s.Token
			}
		}
		if tk1 == "" {
			t.Fatal("send surfaced no suspension")
		}
		// Approving b1 settles the sibling slot; the batch [b2, b3] then
		// parks on the b2 ask with b3 queued behind it.
		_, susp, done := chainStream(t, conv.Resume(nrrCtx(), tk1, Approve()))
		if done || susp == nil || susp.Token == "" {
			t.Fatalf("resume after b1 = done=%v susp=%+v, want a b2 suspension", done, susp)
		}
		runID := parityPeek(t, stack.stores.Checkpoints, susp.Token).RunID

		// Crash window: the client edited the active ask straight through
		// the checkpoint store and died before the resume lease.
		parityConsume(t, stack.stores.Checkpoints, susp.Token, EditArgs(json.RawMessage(`{"id":"b2x"}`)))
		if err := stack.Recover(nrrCtx(), 5); err != nil {
			t.Fatalf("recover over a recorded edit: %v", err)
		}
		if ran := book.ran(); !slices.Equal(ran, []string{"b1"}) {
			t.Fatalf("book executions = %v, want [b1] only", ran)
		}
		res := parityResults(t, stack.stores.SessionLog, "s1")
		if len(res) != 1 || res[0].ID != "b1" {
			t.Fatalf("session results = %+v, want only the settled b1 sibling", res)
		}

		// The edit re-asks the active call with the new arguments: the
		// drive parks again on b2 with the tail untouched.
		if state := parityRunState(t, stack, runID); state != stores.Suspended {
			t.Fatalf("run state = %v, want Suspended on the re-ask", state)
		}
		tok3 := paritySuspensionToken(t, runs, runID)
		if tok3 == "" || tok3 == susp.Token {
			t.Fatalf("re-suspension token = %q, want a fresh token", tok3)
		}
		cp3 := parityPeek(t, stack.stores.Checkpoints, tok3)
		_, est, derr := decodeCheckpoint(cp3, runtime.NewNative(), "chat")
		if derr != nil {
			t.Fatalf("decode re-suspension checkpoint: %v", derr)
		}
		if len(est.Pending) != 2 {
			t.Fatalf("pending queue = %+v, want the active ask plus the tail", est.Pending)
		}
		if est.Pending[0].ID != "b2" || string(est.Pending[0].Args) != `{"id":"b2x"}` {
			t.Fatalf("active ask = %+v, want b2 edited to {\"id\":\"b2x\"}", est.Pending[0])
		}
		if est.Pending[1].ID != "b3" || string(est.Pending[1].Args) != `{"id":"b3"}` {
			t.Fatalf("queue tail = %+v, want b3 with its original arguments", est.Pending[1])
		}
		rec, rerr := decodeNativeBackend(est)
		if rerr != nil {
			t.Fatalf("decode driver record: %v", rerr)
		}
		if rec.Driver == nil || rec.Driver.Batch == nil || len(rec.Driver.Batch.Calls) != 3 {
			t.Fatalf("driver record = %+v, want the three-call batch", rec.Driver)
		}
		sib := rec.Driver.Batch.Results[0]
		if sib.ID != "b1" || sib.Outcome != types.Succeeded {
			t.Fatalf("settled sibling slot = %+v, want the recorded b1 result", sib)
		}
		for _, cu := range rec.Driver.Batch.Calls {
			switch cu.ID {
			case "b2":
				if string(cu.Args) != `{"id":"b2x"}` {
					t.Fatalf("batch slot b2 args = %s, want the edited arguments", cu.Args)
				}
			case "b3":
				if string(cu.Args) != `{"id":"b3"}` {
					t.Fatalf("batch slot b3 args = %s, want the original arguments", cu.Args)
				}
			}
		}
	})

	t.Run("recovery.chained-child-resuspends", func(t *testing.T) {
		h := newParityHarness(t)
		rootTk := parityInvokeRoot(t, h)
		rootCp := h.peek(t, rootTk)
		runID := rootCp.RunID

		parityConsume(t, h.stores.Checkpoints, rootTk, Approve())
		if err := h.convStack().Recover(nrrCtx(), 5); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if state := parityRunState(t, h.convStack(), runID); state != stores.Suspended {
			t.Fatalf("root run state = %v, want Suspended", state)
		}
		tok2 := paritySuspensionToken(t, h.stores.Runs, runID)
		if tok2 == "" || tok2 == rootTk {
			t.Fatalf("re-suspension token = %q, want a fresh token", tok2)
		}
		midTk := h.peek(t, tok2).Child
		if midTk == "" {
			t.Fatal("re-suspended root carries no child token")
		}
		if midTk == rootCp.Child {
			t.Fatal("re-suspension reused the consumed child token")
		}
		leafTk := h.peek(t, midTk).Child
		if leafTk == "" {
			t.Fatal("chained re-suspension lost the leaf level")
		}
		if leafCp := h.peek(t, leafTk); leafCp.Reason != types.HumanApproval {
			t.Fatalf("leaf reason = %v, want HumanApproval on the new ask", leafCp.Reason)
		}
		// The parent call stays unsettled: no result in the session log
		// and the pending call still in the checkpointed state.
		if res := parityResults(t, h.stores.SessionLog, rootCp.SessionID); len(res) != 0 {
			t.Fatalf("root session carries %d results, want no premature settlement", len(res))
		}
		_, est, derr := decodeCheckpoint(h.peek(t, tok2), runtime.NewNative(), "root")
		if derr != nil {
			t.Fatalf("decode re-suspended checkpoint: %v", derr)
		}
		if len(est.Pending) != 1 || est.Pending[0].ID != "r1" {
			t.Fatalf("pending queue = %+v, want the unresolved r1 call", est.Pending)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions = %v, want [book]", ran)
		}
	})

	t.Run("recovery.chained-settlement-idempotent", func(t *testing.T) {
		t.Run("consumed-child-fails-closed", func(t *testing.T) {
			h := newParityHarness(t)
			rootTk := parityInvokeRoot(t, h)
			rootCp := h.peek(t, rootTk)
			runID := rootCp.RunID
			parityConsume(t, h.stores.Checkpoints, rootTk, Approve())

			// The child chain completes out-of-band through its own live
			// resume path; the parent settlement never gets recorded.
			_, susp, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), rootCp.Child, Approve()))
			if done || susp == nil || susp.Token == "" {
				t.Fatalf("first child resume = done=%v susp=%+v, want the second leaf ask", done, susp)
			}
			_, susp2, done2 := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), susp.Token, Approve()))
			if !done2 || susp2 != nil {
				t.Fatalf("second child resume = done=%v susp=%+v, want completion", done2, susp2)
			}
			if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book", "confirm"}) {
				t.Fatalf("leaf executions = %v, want [book confirm]", ran)
			}

			recErr := h.convStack().Recover(nrrCtx(), 5)
			if !errors.Is(recErr, types.ErrTokenConsumed) {
				t.Fatalf("recover err = %v, want ErrTokenConsumed", recErr)
			}
			if state := parityRunState(t, h.convStack(), runID); state != stores.Failed {
				t.Fatalf("root run state = %v, want Failed", state)
			}
			if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book", "confirm"}) {
				t.Fatalf("leaf executions after recover = %v, want exactly [book confirm]", ran)
			}
			if res := parityResults(t, h.stores.SessionLog, rootCp.SessionID); len(res) != 0 {
				t.Fatalf("root session carries %d results, want none", len(res))
			}
		})

		t.Run("recorded-settlement-never-repeats", func(t *testing.T) {
			h := newParityHarness(t)
			rootTk := parityInvokeRoot(t, h)
			rootCp := h.peek(t, rootTk)
			runID := rootCp.RunID

			// The crash landed after the settlement append but before the
			// drive advanced: the child outcome is already durable.
			logCtx := types.WithPrincipal(context.Background(), nrrOwner)
			hist, err := h.stores.SessionLog.Load(logCtx, rootCp.SessionID)
			if err != nil {
				t.Fatalf("load root session: %v", err)
			}
			msg := stampResumeSettlement(withResumeSettlement(logCtx, rootCp), types.Message{
				Role: types.RoleAssistant,
				Blocks: []types.Block{types.ToolResult{
					ID:      "r1",
					Outcome: types.Succeeded,
					Content: []types.Block{types.Text{Text: `"mid done"`}},
				}},
			})
			if _, err := h.stores.SessionLog.Append(logCtx, rootCp.SessionID, hist.Version, msg); err != nil {
				t.Fatalf("seed settlement: %v", err)
			}

			parityConsume(t, h.stores.Checkpoints, rootTk, Approve())
			if err := h.convStack().Recover(nrrCtx(), 5); err != nil {
				t.Fatalf("recover over a recorded settlement: %v", err)
			}
			if state := parityRunState(t, h.convStack(), runID); state != stores.Finished {
				t.Fatalf("root run state = %v, want Finished", state)
			}
			if ran := h.leaf.ran(); len(ran) != 0 {
				t.Fatalf("leaf executed %v during idempotent recovery, want none", ran)
			}
			res := parityResults(t, h.stores.SessionLog, rootCp.SessionID)
			if len(res) != 1 || res[0].ID != "r1" {
				t.Fatalf("root session results = %+v, want the single recorded r1 settlement", res)
			}
		})
	})
}
