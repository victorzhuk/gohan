package eino

import (
	"context"
	"encoding/json"
	"iter"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

type regressionTool struct {
	spec types.ToolSpec
	got  types.ToolUse
	res  types.ToolResult
}

func (t *regressionTool) Spec() types.ToolSpec { return t.spec }

func (t *regressionTool) Call(ctx context.Context, _ json.RawMessage) (types.ToolResult, error) {
	call, _ := types.ToolUseFrom(ctx)
	t.got = call
	return t.res, nil
}

type regressionModel struct {
	turns [][]types.ModelChunk
	i     int
}

func (m *regressionModel) Profile() types.ModelProfile { return conformanceProfile }

func (m *regressionModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		var chunks []types.ModelChunk
		if m.i < len(m.turns) {
			chunks = m.turns[m.i]
			m.i++
		} else {
			chunks = []types.ModelChunk{{Kind: types.DeltaText, Delta: "done"}, {Finish: types.FinishStop}}
		}
		for _, c := range chunks {
			if !yield(c, nil) {
				return
			}
		}
	}
}

func TestTurnToolIdentity(t *testing.T) {
	tool := &regressionTool{
		spec: types.ToolSpec{Name: "echo"},
		res:  types.ToolResult{Outcome: types.Succeeded, Content: []types.Block{types.Text{Text: "ok"}}},
	}
	tt := turnTool{t: tool}
	call := types.ToolUse{ID: "call-9", Name: "echo", Args: json.RawMessage(`{"x":1}`)}
	out, err := tt.InvokableRun(types.WithToolUse(context.Background(), call), `{"x":1}`)
	if err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}
	if tool.got.ID != "call-9" || tool.got.Name != "echo" || string(tool.got.Args) != `{"x":1}` {
		t.Fatalf("carried call = %+v, want full identity call-9 echo with args", tool.got)
	}
	var tr types.ToolResult
	if err := json.Unmarshal([]byte(out), &tr); err != nil {
		t.Fatalf("result json: %v", err)
	}
	if tr.ID != "call-9" {
		t.Fatalf("result ID = %q, want stamped call-9", tr.ID)
	}
	if _, err := tt.InvokableRun(types.WithToolUse(context.Background(), types.ToolUse{ID: "call-1", Name: "other"}), `{}`); err == nil || !strings.Contains(err.Error(), "got call for") {
		t.Fatalf("mismatched target err = %v, want refusal naming the foreign tool", err)
	}
}

func TestLiveReplayToolResultShape(t *testing.T) {
	ctx := context.Background()
	res := types.ToolResult{
		Outcome: types.Failed,
		Content: []types.Block{
			types.Text{Text: "bad"},
			types.Image{MIME: "image/png", Data: []byte{1}},
		},
		Ref: "ref-1",
	}
	tool := &regressionTool{spec: types.ToolSpec{Name: "echo"}, res: res}
	model := &regressionModel{turns: [][]types.ModelChunk{{
		{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "call-1", Name: "echo", Args: json.RawMessage(`{"x":1}`)}},
		{Finish: types.FinishToolUse},
	}}}
	rt, err := New(ctx, &adk.ChatModelAgent{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := rt.Start(ctx, runtime.AgentRun{Model: model, Tools: []types.Tool{tool}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, status, err := rt.Step(ctx, st)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if status == runtime.DoneStatus {
		t.Fatalf("Step status = %v, want Continue after the tool batch", status)
	}
	var live *types.ToolResult
	for _, m := range rt.msgs {
		for _, b := range m.Blocks {
			if tr, ok := b.(types.ToolResult); ok && tr.ID == "call-1" {
				live = &tr
			}
		}
	}
	if live == nil {
		t.Fatalf("live history = %+v, want a ToolResult for call-1", rt.msgs)
	}
	if live.Outcome != res.Outcome || live.Ref != res.Ref || !reflect.DeepEqual(live.Content, res.Content) {
		t.Fatalf("live ToolResult = %+v, want structured result %+v", *live, res)
	}
	replayMsg, err := rt.replayCall(ctx, types.ToolUse{ID: "call-1", Name: "echo", Args: json.RawMessage(`{"x":1}`)})
	if err != nil {
		t.Fatalf("replayCall: %v", err)
	}
	if len(replayMsg.Blocks) != 1 {
		t.Fatalf("replay blocks = %+v, want one ToolResult", replayMsg.Blocks)
	}
	replay, ok := replayMsg.Blocks[0].(types.ToolResult)
	if !ok {
		t.Fatalf("replay block %T, want types.ToolResult", replayMsg.Blocks[0])
	}
	if !reflect.DeepEqual(*live, replay) {
		t.Fatalf("live shape %+v != replay shape %+v", *live, replay)
	}
}

func TestBackendCheckpointRegressions(t *testing.T) {
	ctx := context.Background()
	rt, err := New(ctx, &adk.ChatModelAgent{})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("marshal error propagates", func(t *testing.T) {
		rt.msgs = []types.Message{{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "hi"}},
			Meta:   map[string]any{"bad": make(chan int)},
		}}
		if _, err := rt.withCheckpoint(runtime.State{Turn: 1}); err == nil || !strings.Contains(err.Error(), "encode backend checkpoint") {
			t.Fatalf("withCheckpoint err = %v, want checkpoint marshal error", err)
		}
		rt.msgs = nil
	})
	t.Run("empty bytes rejected", func(t *testing.T) {
		if err := rt.DecodeBackend(nil); err == nil || !strings.Contains(err.Error(), "empty backend checkpoint") {
			t.Fatalf("DecodeBackend(nil) = %v, want empty backend checkpoint rejection", err)
		}
		if err := rt.DecodeBackend([]byte{}); err == nil {
			t.Fatal("DecodeBackend(empty) = nil, want rejection")
		}
	})
	t.Run("valid envelope accepted", func(t *testing.T) {
		rt.msgs = []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}}
		st, err := rt.withCheckpoint(runtime.State{Turn: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.DecodeBackend(st.Backend); err != nil {
			t.Fatalf("DecodeBackend(valid) = %v, want nil", err)
		}
		rt.msgs = nil
	})
	t.Run("backend-less start accepted", func(t *testing.T) {
		started, err := New(ctx, &adk.ChatModelAgent{})
		if err != nil {
			t.Fatal(err)
		}
		st, err := started.Start(ctx, runtime.AgentRun{Model: &requestSpy{profile: conformanceProfile}})
		if err != nil {
			t.Fatal(err)
		}
		if st.Backend != nil {
			t.Fatalf("start backend = %q, want none before a checkpoint", st.Backend)
		}
		st, _, status, err := started.Step(ctx, runtime.State{})
		if err != nil {
			t.Fatalf("Step(empty state): %v", err)
		}
		if status != runtime.DoneStatus {
			t.Fatalf("Step(empty state) status = %v, want Done", status)
		}
	})
}
