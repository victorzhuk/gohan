package agui

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestScenariosTools(t *testing.T) {
	t.Run("agui.frontend-tool", func(t *testing.T) {
		t.Parallel()

		f := newLocalFixture(t, nil,
			modelTurn{
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `{"q":`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `"he`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `llo`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `"}`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup", Args: jsontext.Value(`{"q":"hello"}`)}},
				{Finish: types.FinishToolUse},
			},
			modelTurn{
				{Kind: types.DeltaText, Delta: "the answer is ready"},
				{Finish: types.FinishStop},
			},
		)
		decl := []Tool{{Name: "lookup", Description: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "look up hello"}},
			Tools:    decl,
		})

		starts := decodeFrames[ToolCallStart](t, frames, TypeToolCallStart)
		if len(starts) != 1 || starts[0].ToolCallID != "c1" || starts[0].ToolCallName != "lookup" {
			t.Fatalf("TOOL_CALL_START frames = %+v, want one for lookup c1", starts)
		}
		args := decodeFrames[ToolCallArgs](t, frames, TypeToolCallArgs)
		var joined strings.Builder
		for _, a := range args {
			joined.WriteString(a.Delta)
		}
		if len(args) != 4 || joined.String() != `{"q":"hello"}` {
			t.Fatalf("TOOL_CALL_ARGS frames = %d joined %q, want four fragments building {\"q\":\"hello\"}", len(args), joined.String())
		}
		ends := decodeFrames[ToolCallEnd](t, frames, TypeToolCallEnd)
		if len(ends) != 1 || ends[0].ToolCallID != "c1" {
			t.Fatalf("TOOL_CALL_END frames = %+v, want one for c1", ends)
		}
		if first(frames, TypeToolCallStart) >= first(frames, TypeToolCallArgs) ||
			first(frames, TypeToolCallArgs) >= first(frames, TypeToolCallEnd) ||
			first(frames, TypeToolCallEnd) >= len(frames)-1 {
			t.Fatalf("tool call frames out of order: %v", streamDump(frames))
		}

		fin := decodeFrames[RunFinished](t, frames, TypeRunFinished)
		if len(fin) != 1 || fin[0].Outcome != "interrupt" {
			t.Fatalf("RUN_FINISHED frames = %+v, want one interrupt outcome", fin)
		}
		if len(fin[0].Interrupts) != 1 || fin[0].Interrupts[0].Reason != "awaiting_tool" {
			t.Fatalf("interrupts = %+v, want one awaiting_tool", fin[0].Interrupts)
		}
		token := fin[0].Interrupts[0].ID
		if token == "" {
			t.Fatal("interrupt id is empty")
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		cp, err := f.cps.Peek(ctx, types.ResumeToken(token))
		if err != nil {
			t.Fatalf("checkpoint Peek: %v", err)
		}
		resume := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r2",
			Tools:    decl,
			Resume: &ResumeInput{
				InterruptID: token,
				Status:      "resolved",
				Payload:     json.RawMessage(`"42"`),
			},
		})
		requireFinished(t, resume)
		evs := awaitRunEvents(t, ctx, f.events, cp.RunID)
		reached := false
		var seen []string
		for _, ev := range evs {
			seen = append(seen, fmt.Sprintf("%T", ev.Payload))
			if _, ok := ev.Payload.(types.Done); ok {
				reached = true
			}
		}
		if !reached {
			t.Fatalf("continued run %s did not reach Done; events %v", cp.RunID, seen)
		}
		hist, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("load session: %v", err)
		}
		delivered := false
		for _, m := range hist.Messages {
			if m.Role != types.RoleAssistant {
				continue
			}
			for _, b := range m.Blocks {
				tr, ok := b.(types.ToolResult)
				if !ok || tr.ID != "c1" {
					continue
				}
				if tr.Outcome != types.Succeeded {
					t.Fatalf("delivered result outcome = %v, want succeeded", tr.Outcome)
				}
				if text := concatText(tr.Content); text != `"42"` {
					t.Fatalf("delivered result text = %q, want \"42\"", text)
				}
				delivered = true
			}
		}
		if !delivered {
			t.Fatalf("session history holds no delivered tool result for c1; messages %+v", hist.Messages)
		}
	})

	t.Run("agui.interrupt-roundtrip", func(t *testing.T) {
		t.Parallel()

		f := newApprovalFixture(t)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "needs approval"}},
		})

		fin := decodeFrames[RunFinished](t, frames, TypeRunFinished)
		if len(fin) != 1 || fin[0].Outcome != "interrupt" {
			t.Fatalf("RUN_FINISHED frames = %+v, stream = %v, want one interrupt outcome", fin, streamDump(frames))
		}
		if len(fin[0].Interrupts) != 1 || fin[0].Interrupts[0].Reason != "human_approval" {
			t.Fatalf("interrupts = %+v, want one human_approval", fin[0].Interrupts)
		}
		token := fin[0].Interrupts[0].ID
		if token == "" {
			t.Fatal("interrupt id is empty")
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		cp, err := f.cps.Peek(ctx, types.ResumeToken(token))
		if err != nil {
			t.Fatalf("checkpoint Peek: %v", err)
		}
		resume := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r2",
			Resume:   &ResumeInput{InterruptID: token, Status: "resolved"},
		})
		requireFinished(t, resume)

		evs := awaitRunEvents(t, ctx, f.events, cp.RunID)
		settled := false
		var seen []string
		for _, ev := range evs {
			if te, ok := ev.Payload.(types.TerminalError); ok {
				seen = append(seen, "TerminalError("+string(te.Problem.Code)+": "+te.Problem.Title+")")
				continue
			}
			seen = append(seen, fmt.Sprintf("%T", ev.Payload))
			if tf, ok := ev.Payload.(types.ToolFinished); ok && tf.Result.ID == "c1" {
				settled = true
			}
		}
		if !settled {
			t.Fatalf("no ToolFinished for the ask call c1 in run %s events %v", cp.RunID, seen)
		}
	})

	t.Run("agui.consumed-token", func(t *testing.T) {
		t.Parallel()

		f := newApprovalFixture(t)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "needs approval"}},
		})
		fin := decodeFrames[RunFinished](t, frames, TypeRunFinished)
		if len(fin) != 1 || fin[0].Outcome != "interrupt" || len(fin[0].Interrupts) != 1 {
			t.Fatalf("RUN_FINISHED frames = %+v, stream = %v, want one interrupt", fin, streamDump(frames))
		}
		token := fin[0].Interrupts[0].ID
		if token == "" {
			t.Fatal("interrupt id is empty")
		}

		rctx := types.WithPrincipal(t.Context(), f.principal)
		rcp, err := f.cps.Peek(rctx, types.ResumeToken(token))
		if err != nil {
			t.Fatalf("checkpoint Peek: %v", err)
		}
		resume := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r2",
			Resume:   &ResumeInput{InterruptID: token, Status: "resolved"},
		})
		requireFinished(t, resume)
		awaitRunEvents(t, rctx, f.events, rcp.RunID)
		calls := f.model.(*modelFunc).calls

		again := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r3",
			Resume: &ResumeInput{
				InterruptID: token,
				Status:      "resolved",
				Payload:     json.RawMessage(`"again"`),
			},
		})
		errs := decodeFrames[RunError](t, again, TypeRunError)
		if len(again) != 1 || len(errs) != 1 {
			t.Fatalf("replay frames = %v, want exactly one RUN_ERROR", streamDump(again))
		}
		if errs[0].Code != "token" {
			t.Fatalf("replay error code = %q, want token", errs[0].Code)
		}
		if got := f.model.(*modelFunc).calls; got != calls {
			t.Fatalf("model calls after replay = %d, want unchanged %d", got, calls)
		}
	})
}

// newApprovalFixture wires the ask tool that suspends every call on
// HumanApproval and scripts the model to call it once, then answer in text.
func newApprovalFixture(t *testing.T) *fixture {
	t.Helper()
	ask, err := gohan.NewTool[struct{}, string]("ask", "ask for approval",
		func(ctx context.Context, _ struct{}) (string, error) {
			if _, approved := types.ApprovalFrom(ctx); approved {
				return "approved", nil
			}
			return "", gohan.SuspendTool(types.HumanApproval, map[string]any{"why": "approve"})
		},
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		t.Fatalf("build ask tool: %v", err)
	}
	return newLocalFixture(t, []types.Tool{ask},
		modelTurn{
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "ask", Args: jsontext.Value(`{}`)}, Delta: `{}`},
			{Finish: types.FinishToolUse},
		},
		modelTurn{
			{Kind: types.DeltaText, Delta: "approved and done"},
			{Finish: types.FinishStop},
		},
	)
}

// newLocalFixture mirrors the shared fixture, wiring the conversation
// factory with an allow approval policy and the server with the checkpoint
// store a resume peeks to find the run it continues.
func newLocalFixture(t *testing.T, tools []types.Tool, turns ...modelTurn) *fixture {
	t.Helper()
	profile := types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}
	f := &fixture{
		sessions: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		events:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		cps:       stores.NewMemoryCheckpoints(),
		principal: types.Principal{Subject: "u1", Tenant: "t1"},
	}
	f.model = &modelFunc{profile: profile, turns: turns}
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{SessionLog: f.sessions, Checkpoints: f.cps}),
		gohan.WithModels(f.model),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: profile.Name,
			Tools:   tools,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	f.stack = stack
	srv, err := NewServer(
		func(frontend []types.Tool) (gohan.Conversation, error) {
			return gohan.NewNativeConversationWithTools(f.stack, "chat", frontend,
				gohan.WithConversationRuns(f.runs),
				gohan.WithConversationEventLog(f.events),
				gohan.WithConversationApprovalPolicy(allowPolicy{}),
			)
		},
		WithEventLog(f.events),
		WithRuns(f.runs),
		WithSessionLog(f.sessions),
		WithCheckpoints(f.cps),
		WithPrincipal(f.principal),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	f.server = srv
	f.http = httptest.NewServer(srv.Handler())
	t.Cleanup(f.http.Close)
	return f
}

// allowPolicy approves every ask with the zero policy: no scope, quorum
// falls back to one, so the transport principal is an eligible approver.
type allowPolicy struct{}

func (allowPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{}, nil
}

// first returns the index of the first frame of one type, or a value past
// the end when the type is absent.
func first(frames []sseFrame, typ EventType) int {
	for i, fr := range frames {
		if fr.typ == typ {
			return i
		}
	}
	return len(frames)
}

// streamDump lists type:data pairs in stream order for failure output.
func streamDump(frames []sseFrame) []string {
	out := make([]string, len(frames))
	for i, fr := range frames {
		out[i] = string(fr.typ) + ": " + string(fr.data)
	}
	return out
}

// awaitRunEvents polls the run's events until the terminal Done event
// appears or the deadline passes. A resumed run's first SSE attach replays
// the recorded suspension as its terminal frame, so the continuation is
// observed through the event log.
func awaitRunEvents(t *testing.T, ctx context.Context, log *stores.MemoryEventLog, runID string) []stores.Event {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		evs := readEvents(t, ctx, log, runID)
		for _, ev := range evs {
			if _, ok := ev.Payload.(types.Done); ok {
				return evs
			}
		}
		if time.Now().After(deadline) {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
}
