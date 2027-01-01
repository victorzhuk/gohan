package adkgo

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"math"
	"reflect"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

type resumedIC struct {
	agent.StrictContextMock
	id string
}

func (c *resumedIC) ResumedInput(id string) (any, bool) {
	if id == c.id {
		return map[string]any{"response": "approved"}, true
	}
	return nil, false
}

type captureTool struct {
	args any
}

func (*captureTool) Name() string        { return "echo" }
func (*captureTool) Description() string { return "captures arguments" }
func (*captureTool) IsLongRunning() bool { return false }

func (t *captureTool) Run(_ agent.Context, args any) (map[string]any, error) {
	t.args = args
	return map[string]any{"ok": true}, nil
}

func TestRuntimeParityContracts(t *testing.T) {
	t.Run("checkpoint_serializes_pending_turn_once", func(t *testing.T) {
		tool := &replayTool{}
		model := gohantest.NewScriptedModel(conformanceProfile,
			gohantest.ToolCall("approve", map[string]string{"n": "1"}),
			gohantest.Text("done"),
		)
		rt, err := New(context.Background())
		if err != nil {
			t.Fatalf("New error = %v", err)
		}
		st, err := rt.Start(context.Background(), runtime.AgentRun{
			Model:    model,
			Tools:    []types.Tool{tool},
			Assemble: assembleIdentity,
		})
		if err != nil {
			t.Fatalf("Start error = %v", err)
		}
		st, _, _, err = rt.Step(context.Background(), st)
		var se *types.SuspendError
		if !errors.As(err, &se) {
			t.Fatalf("Step err = %v, want a typed SuspendError", err)
		}
		var cp backendCheckpoint
		if err := json.Unmarshal(st.Backend, &cp); err != nil {
			t.Fatalf("decode envelope: %v", err)
		}
		if len(cp.Msgs) != 1 {
			t.Fatalf("checkpoint messages = %d, want the single assistant turn carrying the pending call", len(cp.Msgs))
		}
		pendingTurns := 0
		for _, msg := range cp.Msgs {
			for _, b := range msg.Blocks {
				if u, ok := b.(types.ToolUse); ok && u.ID == "call_approve" {
					pendingTurns++
				}
			}
		}
		if pendingTurns != 1 {
			t.Fatalf("pending call_approve appears %d times in the checkpoint, want once", pendingTurns)
		}
	})

	t.Run("suspend_payload_clears_with_error", func(t *testing.T) {
		rt := &Runtime{
			suspendPayload: "stale",
			suspendErr:     &types.SuspendError{Reason: types.HumanApproval},
		}
		if got := rt.takeSuspend(); got == nil || got.Reason != types.HumanApproval {
			t.Fatalf("takeSuspend = %v, want the held SuspendError", got)
		}
		if rt.suspendPayload != nil || rt.suspendErr != nil {
			t.Fatalf("suspend state = %v/%v, want both cleared", rt.suspendErr, rt.suspendPayload)
		}

		stale := &Runtime{suspendPayload: "stale"}
		it := func(yield func(*session.Event, error) bool) {
			yield(&session.Event{LongRunningToolIDs: []string{"call_stale"}}, nil)
		}
		err := stale.drain(context.Background(), it)
		var se *types.SuspendError
		if !errors.As(err, &se) {
			t.Fatalf("drain err = %v, want a typed SuspendError", err)
		}
		if se.Payload != nil {
			t.Fatalf("suspend payload = %v, want the stale payload cleared", se.Payload)
		}
	})

	t.Run("checkpoint_marshal_error_propagates", func(t *testing.T) {
		rt, err := New(context.Background())
		if err != nil {
			t.Fatalf("New error = %v", err)
		}
		rt.msgs = []types.Message{{
			Role: types.RoleUser,
			Meta: map[string]any{"bad": math.NaN()},
		}}
		st, err := rt.withCheckpoint(runtime.State{Turn: 1})
		if err == nil {
			t.Fatal("withCheckpoint passed an unencodable history")
		}
		if len(st.Backend) != 0 {
			t.Fatalf("backend = %q, want none on marshal error", st.Backend)
		}
		if _, err := rt.park(runtime.State{}, &types.SuspendError{}); err == nil {
			t.Fatal("park swallowed the checkpoint marshal error")
		}
	})

	t.Run("empty_backend_rejected_start_state_preserved", func(t *testing.T) {
		rt, err := New(context.Background())
		if err != nil {
			t.Fatalf("New error = %v", err)
		}
		if err := rt.DecodeBackend(nil); err == nil {
			t.Fatal("DecodeBackend(nil) passed, want an error")
		}
		if err := rt.DecodeBackend([]byte{}); err == nil {
			t.Fatal("DecodeBackend(empty) passed, want an error")
		}

		if _, err := rt.Start(context.Background(), runtime.AgentRun{
			Model: gohantest.NewScriptedModel(conformanceProfile, gohantest.Text("done")),
			History: stores.History{Messages: []types.Message{
				{ID: "h-1", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "old"}}},
			}},
			Input: []types.Message{
				{ID: "in-1", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
			},
		}); err != nil {
			t.Fatalf("Start error = %v", err)
		}
		startMsgs := append([]types.Message(nil), rt.msgs...)
		rt.restore(runtime.State{})
		if !reflect.DeepEqual(rt.msgs, startMsgs) {
			t.Fatalf("restore on a backend-less start state changed history: %+v, want %+v", rt.msgs, startMsgs)
		}

		st, err := rt.withCheckpoint(runtime.State{Turn: 3})
		if err != nil {
			t.Fatalf("withCheckpoint error = %v", err)
		}
		if err := rt.DecodeBackend(st.Backend); err != nil {
			t.Fatalf("DecodeBackend(valid) error = %v", err)
		}
		fresh := &Runtime{}
		fresh.restore(st)
		if !reflect.DeepEqual(fresh.msgs, rt.msgs) {
			t.Fatalf("restored history = %+v, want %+v", fresh.msgs, rt.msgs)
		}
	})

	t.Run("exact_numeric_lexemes_preserved", func(t *testing.T) {
		const raw = `{"big":9007199254740993}`
		in := []types.Message{{
			Role: types.RoleAssistant,
			Blocks: []types.Block{types.ToolUse{
				ID:   "call_big",
				Name: "echo",
				Args: jsontext.Value(raw),
			}},
		}}
		encoded, err := EncodeMessages("adkgo", in)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		args := encoded[0].Parts[0].FunctionCall.Args
		num, ok := args["big"].(json.Number)
		if !ok || string(num) != "9007199254740993" {
			t.Fatalf("encoded big = %#v, want json.Number 9007199254740993", args["big"])
		}
		decoded, err := DecodeMessages("adkgo", encoded)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		use, ok := decoded[0].Blocks[0].(types.ToolUse)
		if !ok || string(use.Args) != raw {
			t.Fatalf("decoded tool args = %s, want the exact %s", use.Args, raw)
		}
		encoded[0].Parts[0].PartMetadata = nil
		decoded, err = DecodeMessages("adkgo", encoded)
		if err != nil {
			t.Fatalf("decode without payload: %v", err)
		}
		use, ok = decoded[0].Blocks[0].(types.ToolUse)
		if !ok || string(use.Args) != raw {
			t.Fatalf("decoded tool args without payload = %s, want the exact %s", use.Args, raw)
		}

		capture := &captureTool{}
		bridged, err := NewForeignTool(context.Background(), capture, types.ToolSpec{Name: "echo"})
		if err != nil {
			t.Fatalf("NewForeignTool error = %v", err)
		}
		if _, err := bridged.Call(runCtx(), json.RawMessage(raw)); err != nil {
			t.Fatalf("foreign Call error = %v", err)
		}
		gotArgs, ok := capture.args.(map[string]any)
		if !ok {
			t.Fatalf("captured args = %T, want map[string]any", capture.args)
		}
		num, ok = gotArgs["big"].(json.Number)
		if !ok || string(num) != "9007199254740993" {
			t.Fatalf("foreign tool arg = %#v, want json.Number 9007199254740993", gotArgs["big"])
		}
	})

	t.Run("pending_replay_preserves_live_agent_context", func(t *testing.T) {
		foreign := &adkForeign{}
		bridged, err := NewForeignTool(context.Background(), foreign, types.ToolSpec{Name: "echo"})
		if err != nil {
			t.Fatalf("NewForeignTool error = %v", err)
		}
		model := gohantest.NewScriptedModel(conformanceProfile, gohantest.Text("done"))
		rt, err := New(context.Background())
		if err != nil {
			t.Fatalf("New error = %v", err)
		}
		if _, err := rt.Start(context.Background(), runtime.AgentRun{
			Model:    model,
			Tools:    []types.Tool{bridged},
			Assemble: assembleIdentity,
		}); err != nil {
			t.Fatalf("Start error = %v", err)
		}
		st := runtime.State{Pending: []types.ToolUse{{
			ID:   "call_echo",
			Name: "echo",
			Args: jsontext.Value(`{"in":"1"}`),
		}}}
		_, _, status, err := rt.Step(context.Background(), st)
		if err != nil {
			t.Fatalf("Step replay error = %v, want the bridged foreign tool to run under a live agent.Context", err)
		}
		if status != runtime.DoneStatus {
			t.Fatalf("status = %v, want done", status)
		}
		if foreign.runCalls != 1 {
			t.Fatalf("foreign run calls = %d, want 1", foreign.runCalls)
		}
		if _, ok := foreign.lastCtx.(agent.Context); !ok {
			t.Fatalf("foreign tool ctx = %T, want agent.Context", foreign.lastCtx)
		}
		use, ok := types.ToolUseFrom(foreign.lastCtx)
		if !ok || use.ID != "call_echo" {
			t.Fatalf("foreign tool saw ToolUse %+v ok=%v, want call_echo", use, ok)
		}
	})

	t.Run("native_resume_preserves_live_agent_context", func(t *testing.T) {
		foreign := &adkForeign{}
		bridged, err := NewForeignTool(context.Background(), foreign, types.ToolSpec{Name: "echo"})
		if err != nil {
			t.Fatalf("NewForeignTool error = %v", err)
		}
		rt, err := New(context.Background())
		if err != nil {
			t.Fatalf("New error = %v", err)
		}
		if _, err := rt.Start(context.Background(), runtime.AgentRun{
			Model:    gohantest.NewScriptedModel(conformanceProfile, gohantest.Text("done")),
			Tools:    []types.Tool{bridged},
			Assemble: assembleIdentity,
		}); err != nil {
			t.Fatalf("Start error = %v", err)
		}
		rt.resumeID = "call_echo"
		rt.resumeCalls = []types.ToolUse{{
			ID:   "call_echo",
			Name: "echo",
			Args: jsontext.Value(`{"in":"1"}`),
		}}
		ctx := runCtx().(agent.Context)
		ic := &resumedIC{StrictContextMock: agent.StrictContextMock{Ctx: context.Background()}, id: "call_echo"}
		rt.runResume(ctx, ic, func(ev *session.Event, err error) bool {
			t.Fatalf("runResume yielded %v, %v, want a silent approval", ev, err)
			return false
		})
		if !rt.resumeDone {
			t.Fatal("resumeDone = false, want the approved call settled")
		}
		if foreign.runCalls != 1 {
			t.Fatalf("foreign run calls = %d, want 1", foreign.runCalls)
		}
		if _, ok := foreign.lastCtx.(agent.Context); !ok {
			t.Fatalf("foreign tool ctx = %T, want agent.Context", foreign.lastCtx)
		}
		use, ok := types.ToolUseFrom(foreign.lastCtx)
		if !ok || use.ID != "call_echo" {
			t.Fatalf("foreign tool saw ToolUse %+v ok=%v, want call_echo", use, ok)
		}
	})
}
