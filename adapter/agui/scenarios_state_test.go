package agui

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/types"
)

// blockGuard rejects every client state it is consulted on.
type blockGuard struct{}

func (blockGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return types.Decision[guards.GuardVerdict]{
		Value:      guards.GuardVerdict{Action: guards.Block, Reason: "no"},
		Confidence: 1,
	}, nil
}

func TestScenariosState(t *testing.T) {
	t.Parallel()

	t.Run("agui.state-patch", func(t *testing.T) {
		t.Parallel()

		setState, err := gohan.NewTool[struct{}, string]("set_state", "set shared state",
			func(ctx context.Context, _ struct{}) (string, error) {
				ctx = gohan.WithStatePatch(ctx, []types.PatchOp{{Op: "replace", Path: "/A", Value: 2}})
				_, err := gohan.SetSharedState(ctx, struct{ A, B, C int }{A: 2})
				return "ok", err
			}, gohan.WithEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("build set_state tool: %v", err)
		}
		f := newFixtureWithTools(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			[]types.Tool{setState},
			modelTurn{
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "set_state", Args: jsontext.Value(`{}`)}, Finish: types.FinishToolUse},
			},
			modelTurn{
				{Kind: types.DeltaText, Delta: "state set"},
				{Finish: types.FinishStop},
			},
		)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "set A"}},
		})
		requireFinished(t, frames)

		deltas := decodeFrames[StateDelta](t, frames, TypeStateDelta)
		if len(deltas) != 1 {
			t.Fatalf("STATE_DELTA frames = %d, want 1", len(deltas))
		}
		if len(deltas[0].Delta) != 1 {
			t.Fatalf("STATE_DELTA carried %d ops, want 1", len(deltas[0].Delta))
		}
		op := deltas[0].Delta[0]
		if op.Op != "replace" || op.Path != "/A" {
			t.Fatalf("STATE_DELTA op = %s %s, want replace /A", op.Op, op.Path)
		}
		if v, ok := op.Value.(float64); !ok || v != float64(2) {
			t.Fatalf("STATE_DELTA op value = %v (%T), want float64(2)", op.Value, op.Value)
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		run, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(RunAgentInput{ThreadID: "s1", RunID: "r1"}))
		if err != nil {
			t.Fatalf("runs.ByOperation: %v", err)
		}
		var changes []types.StateChanged
		for _, ev := range readEvents(t, ctx, f.events, run.RunID) {
			if sc, ok := ev.Payload.(types.StateChanged); ok {
				changes = append(changes, sc)
			}
		}
		if len(changes) != 1 {
			t.Fatalf("StateChanged events = %d, want 1", len(changes))
		}
		if changes[0].Version != 1 {
			t.Fatalf("StateChanged.Version = %d, want 1", changes[0].Version)
		}
		if len(changes[0].Patch) != 1 {
			t.Fatalf("StateChanged.Patch carries %d ops, want 1", len(changes[0].Patch))
		}
	})

	t.Run("agui.client-state-guarded", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, types.ModelProfile{Name: "native"})
		srv, err := NewServer(f.factory,
			WithCheckpoints(f.cps),
			WithEventLog(f.events),
			WithRuns(f.runs),
			WithSessionLog(f.sessions),
			WithPrincipal(f.principal),
			WithGuard(blockGuard{}),
		)
		if err != nil {
			t.Fatalf("guarded server: %v", err)
		}
		guarded := httptest.NewServer(srv.Handler())
		t.Cleanup(guarded.Close)
		f.http = guarded

		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			State:    json.RawMessage(`{"A":1}`),
		})
		if len(frames) != 1 {
			t.Fatalf("frames = %d, want a single RUN_ERROR frame", len(frames))
		}
		if frames[0].typ != TypeRunError {
			t.Fatalf("frame type = %s, want RUN_ERROR", frames[0].typ)
		}
		var re RunError
		if err := json.Unmarshal(frames[0].data, &re); err != nil {
			t.Fatalf("decode RUN_ERROR frame: %v", err)
		}
		if re.Code != "guard" || re.Message != "no" {
			t.Fatalf("RUN_ERROR = %s %q, want guard no", re.Code, re.Message)
		}
		if calls := f.model.(*modelFunc).calls; calls != 0 {
			t.Fatalf("model calls = %d, want 0", calls)
		}
	})

	t.Run("agui.tool-call-args-per-delta", func(t *testing.T) {
		t.Parallel()

		lookup, err := gohan.NewTool[struct {
			Q string
		}, string]("lookup", "lookup",
			func(_ context.Context, in struct {
				Q string
			}) (string, error) {
				return "answer to " + in.Q, nil
			}, gohan.WithEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("build lookup tool: %v", err)
		}
		f := newFixtureWithTools(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			[]types.Tool{lookup},
			modelTurn{
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `{"q":`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `"he`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `llo`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `"}`},
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup", Args: jsontext.Value(`{"q":"hello"}`)}},
				{Finish: types.FinishToolUse},
			},
			modelTurn{
				{Kind: types.DeltaText, Delta: "done"},
				{Finish: types.FinishStop},
			},
		)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "lookup hello"}},
		})
		requireFinished(t, frames)

		var order []EventType
		var args strings.Builder
		for _, fr := range frames {
			switch fr.typ {
			case TypeToolCallStart:
				var st ToolCallStart
				if err := json.Unmarshal(fr.data, &st); err != nil {
					t.Fatalf("decode TOOL_CALL_START frame: %v", err)
				}
				if st.ToolCallID == "c1" {
					order = append(order, fr.typ)
				}
			case TypeToolCallArgs:
				var ta ToolCallArgs
				if err := json.Unmarshal(fr.data, &ta); err != nil {
					t.Fatalf("decode TOOL_CALL_ARGS frame: %v", err)
				}
				if ta.ToolCallID == "c1" {
					order = append(order, fr.typ)
					args.WriteString(ta.Delta)
				}
			case TypeToolCallEnd:
				var te ToolCallEnd
				if err := json.Unmarshal(fr.data, &te); err != nil {
					t.Fatalf("decode TOOL_CALL_END frame: %v", err)
				}
				if te.ToolCallID == "c1" {
					order = append(order, fr.typ)
				}
			}
		}
		wantOrder := []EventType{
			TypeToolCallStart,
			TypeToolCallArgs, TypeToolCallArgs, TypeToolCallArgs, TypeToolCallArgs,
			TypeToolCallEnd,
		}
		if !slices.Equal(order, wantOrder) {
			t.Fatalf("tool call frame order = %v, want %v", order, wantOrder)
		}
		if got := args.String(); got != `{"q":"hello"}` {
			t.Fatalf("TOOL_CALL_ARGS deltas = %q, want %q", got, `{"q":"hello"}`)
		}
	})

	t.Run("agui.run-error-code", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, types.ModelProfile{Name: "native"})
		seed := types.WithPrincipal(context.Background(), types.Principal{Subject: "x", Tenant: "t2"})
		if _, err := f.sessions.Append(seed, "s1", 0,
			types.Message{ID: "m1", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
			t.Fatalf("seed session: %v", err)
		}

		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u2", Role: RoleUser, Content: "hello"}},
		})
		if len(frames) != 1 {
			t.Fatalf("frames = %d, want a single RUN_ERROR frame", len(frames))
		}
		if frames[0].typ != TypeRunError {
			t.Fatalf("frame type = %s, want RUN_ERROR", frames[0].typ)
		}
		var re RunError
		if err := json.Unmarshal(frames[0].data, &re); err != nil {
			t.Fatalf("decode RUN_ERROR frame: %v", err)
		}
		if re.Code != "gohan.session_forbidden" || re.Message != "Session forbidden" {
			t.Fatalf("RUN_ERROR = %s %q, want gohan.session_forbidden Session forbidden", re.Code, re.Message)
		}
	})
}
