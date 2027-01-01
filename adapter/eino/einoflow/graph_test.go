package einoflow

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	gohanruntime "github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var testProfile = types.ModelProfile{Name: "p", Version: "v1"}

// scriptGraphModel answers every call with the scripted chunks.
type scriptGraphModel struct {
	chunks []types.ModelChunk
	calls  int
}

func (m *scriptGraphModel) Profile() types.ModelProfile { return testProfile }

func (m *scriptGraphModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls++
	chunks := m.chunks
	return func(yield func(types.ModelChunk, error) bool) {
		for _, c := range chunks {
			if !yield(c, nil) {
				return
			}
		}
	}
}

// rawTool is the ungoverned worker a governed decorator wraps.
type rawTool struct {
	steps *[]string
}

func (t rawTool) Spec() types.ToolSpec { return types.ToolSpec{Name: "ping"} }

func (t rawTool) Call(_ context.Context, _ json.RawMessage) (types.ToolResult, error) {
	if t.steps != nil {
		*t.steps = append(*t.steps, "tool")
	}
	return types.ToolResult{Content: []types.Block{types.Text{Text: "pong"}}}, nil
}

// gatedTool records the gate step and composes the raw tool through the
// canonical chain, mirroring the governed decoration the run composes.
type gatedTool struct {
	inner types.Tool
	steps *[]string
}

func (t gatedTool) Spec() types.ToolSpec { return t.inner.Spec() }

func (t gatedTool) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	*t.steps = append(*t.steps, "gate")
	inner := t.inner
	steps := t.steps
	fn := chains.ComposeToolChain(chains.ToolChain{{
		Name: "guard",
		Kind: chains.KindGuard,
		Use: func(next types.ToolFunc) types.ToolFunc {
			return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
				*steps = append(*steps, "guard")
				return next(ctx, call)
			}
		},
	}}, func(_ context.Context, _ types.ToolUse) (types.ToolResult, error) {
		return inner.Call(ctx, args)
	})
	return fn(ctx, types.ToolUse{Name: t.inner.Spec().Name})
}

// rawChatModel is a chat model built outside the builders.
type rawChatModel struct {
	calls *int
}

func (m rawChatModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	if m.calls != nil {
		*m.calls++
	}
	return &schema.Message{Role: schema.Assistant}, nil
}

func (rawChatModel) Stream(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, _ := rawChatModel{}.Generate(context.Background(), in)
	return schema.StreamReaderFromArray([]*schema.Message{msg}), nil
}

// compileGraph compiles the governed one-shot graph: model then tools.
// The chat model node consumes []*schema.Message and produces one message;
// the tools node consumes the batch back.
func compileGraph(t *testing.T, ctx context.Context, m types.Model, tools ...types.Tool) compose.Runnable[string, []*schema.Message] {
	t.Helper()
	tn, err := ToolsNode(ctx, tools...)
	if err != nil {
		t.Fatalf("ToolsNode: %v", err)
	}
	g := compose.NewGraph[string, []*schema.Message]()
	in := compose.InvokableLambda(func(_ context.Context, s string) ([]*schema.Message, error) {
		return []*schema.Message{{Role: schema.User, Content: s}}, nil
	})
	if err := g.AddLambdaNode("in", in); err != nil {
		t.Fatalf("AddLambdaNode: %v", err)
	}
	if err := g.AddChatModelNode("model", ModelNode(m)); err != nil {
		t.Fatalf("AddChatModelNode: %v", err)
	}
	if err := g.AddToolsNode("tools", tn); err != nil {
		t.Fatalf("AddToolsNode: %v", err)
	}
	if err := g.AddEdge(compose.START, "in"); err != nil {
		t.Fatalf("AddEdge start: %v", err)
	}
	if err := g.AddEdge("in", "model"); err != nil {
		t.Fatalf("AddEdge in: %v", err)
	}
	if err := g.AddEdge("model", "tools"); err != nil {
		t.Fatalf("AddEdge model: %v", err)
	}
	if err := g.AddEdge("tools", compose.END); err != nil {
		t.Fatalf("AddEdge end: %v", err)
	}
	r, err := Compile(ctx, g)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return r
}

func TestTurnOutputFold(t *testing.T) {
	t.Run("tool-use-block-identity", func(t *testing.T) {
		o := &turnOutput{}
		o.fold(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap", Args: []byte(`{"a":`)}})
		o.fold(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap", Args: []byte(`{"a":1}`)}})
		o.fold(types.ModelChunk{ToolUse: &types.ToolUse{ID: "c2", Name: "swap"}})
		if len(o.calls) != 2 {
			t.Fatalf("calls = %d, want one entry per call id", len(o.calls))
		}
		if o.calls[0].ID != "c1" || string(o.calls[0].Args) != `{"a":1}` {
			t.Errorf("calls[0] = %s(%s), want the complete c1 call", o.calls[0].ID, o.calls[0].Args)
		}
		if o.calls[1].ID != "c2" {
			t.Errorf("calls[1] = %s, want c2", o.calls[1].ID)
		}
	})
}

func toolUseChunk() types.ModelChunk {
	return types.ModelChunk{ToolUse: &types.ToolUse{ID: "call_1", Name: "ping"}}
}

func TestGraphFlow(t *testing.T) {
	t.Run("runtime.governed-components-in-eino-graph", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		m := &scriptGraphModel{chunks: []types.ModelChunk{toolUseChunk()}}
		r := compileGraph(t, ctx, m, gatedTool{inner: rawTool{steps: steps}, steps: steps})
		f := FromRunnable[string, []*schema.Message](r)
		out, err := f.Invoke(types.WithPrincipal(ctx, types.Principal{Subject: "alice", Tenant: "t1"}), "hi")
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(out) != 1 || out[0].Role != schema.Tool || out[0].ToolCallID != "call_1" {
			t.Fatalf("out = %+v, want one tool result message for call_1", out)
		}
		if !strings.Contains(out[0].Content, "pong") {
			t.Errorf("tool result content = %q, want the ping result", out[0].Content)
		}
		if got := *steps; len(got) != 3 || got[0] != "gate" || got[1] != "guard" || got[2] != "tool" {
			t.Fatalf("chain steps = %v, want gate, guard, tool", got)
		}
		if m.calls != 1 {
			t.Errorf("model calls = %d, want one", m.calls)
		}
	})

	t.Run("ungoverned_component_reported", func(t *testing.T) {
		issues := Check(rawChatModel{}, &compose.ToolsNode{}, governedTool{t: rawTool{}})
		if len(issues) != 3 {
			t.Fatalf("Check = %+v, want the raw chat model, raw tools node and raw tool reported", issues)
		}
		if issues[0].Reason != "chat model not built by einoflow.ModelNode" {
			t.Errorf("reason = %q, want the ModelNode reason", issues[0].Reason)
		}
		if issues[1].Component != "*compose.ToolsNode" || issues[1].Reason != "tools node not built by einoflow.ToolsNode" {
			t.Errorf("issue = %+v, want the unbuilt tools node reported", issues[1])
		}
		if issues[2].Reason != "tool node not built by einoflow.ToolsNode" {
			t.Errorf("reason = %q, want the ToolsNode reason for a tool", issues[2].Reason)
		}
		m := &scriptGraphModel{}
		if issues := Check(ModelNode(m)); len(issues) != 0 {
			t.Errorf("Check(ModelNode) = %+v, want no issues", issues)
		}
		ctx := context.Background()
		tn, err := ToolsNode(ctx, rawTool{})
		if err != nil {
			t.Fatalf("ToolsNode: %v", err)
		}
		if issues := Check(tn); len(issues) != 0 {
			t.Errorf("Check(ToolsNode) = %+v, want no issues", issues)
		}
	})
}

func TestGraphExportAudited(t *testing.T) {
	t.Run("runtime.graph-export-audited", func(t *testing.T) {
		ctx := context.Background()
		auth := types.WithPrincipal(ctx, types.Principal{Subject: "alice", Tenant: "t1"})
		steps := &[]string{}
		tn, err := ToolsNode(ctx, gatedTool{inner: rawTool{steps: steps}, steps: steps})
		if err != nil {
			t.Fatalf("ToolsNode: %v", err)
		}

		rawCalls := 0
		rawGraph := compose.NewGraph[string, []*schema.Message]()
		if err := rawGraph.AddLambdaNode("in", compose.InvokableLambda(func(_ context.Context, s string) ([]*schema.Message, error) {
			return []*schema.Message{{Role: schema.User, Content: s}}, nil
		})); err != nil {
			t.Fatalf("AddLambdaNode: %v", err)
		}
		if err := rawGraph.AddChatModelNode("model", rawChatModel{calls: &rawCalls}); err != nil {
			t.Fatalf("AddChatModelNode: %v", err)
		}
		if err := rawGraph.AddToolsNode("tools", tn); err != nil {
			t.Fatalf("AddToolsNode: %v", err)
		}
		wireModelGraph(t, rawGraph)
		if _, err := Compile(ctx, rawGraph); !errors.Is(err, ErrUnverifiedGraph) || !strings.Contains(err.Error(), "rawChatModel") {
			t.Fatalf("Compile(raw model) err = %v, want ErrUnverifiedGraph naming rawChatModel", err)
		}
		if rawCalls != 0 || len(*steps) != 0 {
			t.Fatalf("refused compile ran nodes: model calls = %d, steps = %v", rawCalls, *steps)
		}

		modelCalls := &scriptGraphModel{chunks: []types.ModelChunk{toolUseChunk()}}
		rawTools, err := compose.NewToolNode(ctx, &compose.ToolsNodeConfig{
			Tools: []tool.BaseTool{governedTool{t: rawTool{steps: steps}}},
		})
		if err != nil {
			t.Fatalf("NewToolNode: %v", err)
		}
		toolsGraph := compose.NewGraph[string, []*schema.Message]()
		if err := toolsGraph.AddLambdaNode("in", compose.InvokableLambda(func(_ context.Context, s string) ([]*schema.Message, error) {
			return []*schema.Message{{Role: schema.User, Content: s}}, nil
		})); err != nil {
			t.Fatalf("AddLambdaNode: %v", err)
		}
		if err := toolsGraph.AddChatModelNode("model", ModelNode(modelCalls)); err != nil {
			t.Fatalf("AddChatModelNode: %v", err)
		}
		if err := toolsGraph.AddToolsNode("tools", rawTools); err != nil {
			t.Fatalf("AddToolsNode: %v", err)
		}
		wireModelGraph(t, toolsGraph)
		if _, err := Compile(ctx, toolsGraph); !errors.Is(err, ErrUnverifiedGraph) || !strings.Contains(err.Error(), "tools node not built by einoflow.ToolsNode") {
			t.Fatalf("Compile(raw tools) err = %v, want ErrUnverifiedGraph naming the tools node", err)
		}
		if modelCalls.calls != 0 || len(*steps) != 0 {
			t.Fatalf("refused tools compile ran nodes: model calls = %d, steps = %v", modelCalls.calls, *steps)
		}

		bypassModel := &scriptGraphModel{chunks: []types.ModelChunk{{Kind: types.DeltaText, Delta: "ok"}}}
		ran := &[]string{}
		bypass := compose.NewGraph[string, string]()
		if err := bypass.AddLambdaNode("in", compose.InvokableLambda(func(_ context.Context, s string) ([]*schema.Message, error) {
			*ran = append(*ran, "in")
			return []*schema.Message{{Role: schema.User, Content: s}}, nil
		})); err != nil {
			t.Fatalf("AddLambdaNode: %v", err)
		}
		if err := bypass.AddChatModelNode("model", ModelNode(bypassModel)); err != nil {
			t.Fatalf("AddChatModelNode: %v", err)
		}
		if err := bypass.AddLambdaNode("out", compose.InvokableLambda(func(_ context.Context, msg *schema.Message) (string, error) {
			*ran = append(*ran, "out")
			return msg.Content, nil
		})); err != nil {
			t.Fatalf("AddLambdaNode out: %v", err)
		}
		for _, edge := range [][2]string{{compose.START, "in"}, {"in", "model"}, {"model", "out"}, {"out", compose.END}} {
			if err := bypass.AddEdge(edge[0], edge[1]); err != nil {
				t.Fatalf("AddEdge %s->%s: %v", edge[0], edge[1], err)
			}
		}
		bypassRun, err := bypass.Compile(ctx)
		if err != nil {
			t.Fatalf("Compile bypass: %v", err)
		}
		got, err := FromRunnable[string, string](bypassRun).Invoke(auth, "hi")
		if !errors.Is(err, ErrUnverifiedGraph) {
			t.Fatalf("Invoke on raw-compiled runnable err = %v, want ErrUnverifiedGraph", err)
		}
		if got != "" || len(*ran) != 0 || bypassModel.calls != 0 {
			t.Fatalf("unverified runnable ran: out = %q, steps = %v, model calls = %d", got, *ran, bypassModel.calls)
		}

		runModel := &scriptGraphModel{chunks: []types.ModelChunk{toolUseChunk()}}
		runSteps := &[]string{}
		audited := compileGraph(t, ctx, runModel, gatedTool{inner: rawTool{steps: runSteps}, steps: runSteps})
		out, err := FromRunnable[string, []*schema.Message](audited).Invoke(auth, "hi")
		if err != nil {
			t.Fatalf("Invoke audited: %v", err)
		}
		if len(out) != 1 || runModel.calls != 1 || len(*runSteps) != 3 {
			t.Fatalf("audited run: out = %+v, model calls = %d, steps = %v", out, runModel.calls, *runSteps)
		}
	})
}

// wireModelGraph connects the governed model-then-tools graph shape.
func wireModelGraph(t *testing.T, g *compose.Graph[string, []*schema.Message]) {
	t.Helper()
	for _, edge := range [][2]string{{compose.START, "in"}, {"in", "model"}, {"model", "tools"}, {"tools", compose.END}} {
		if err := g.AddEdge(edge[0], edge[1]); err != nil {
			t.Fatalf("AddEdge %s->%s: %v", edge[0], edge[1], err)
		}
	}
}

func TestGraphFlowGoverning(t *testing.T) {
	t.Run("graph_flow_reports_done_from_the_harness", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		m := &scriptGraphModel{chunks: []types.ModelChunk{toolUseChunk()}}
		r := compileGraph(t, ctx, m, gatedTool{inner: rawTool{steps: steps}, steps: steps})
		fl, ok := FromRunnable[string, []*schema.Message](r).(*graphFlow[string, []*schema.Message])
		if !ok {
			t.Fatal("FromRunnable returned an unexpected flow type")
		}
		run := &graphRun[string, []*schema.Message]{f: fl, in: "hi"}
		var done bool
		for ev, err := range gohan.Drive(ctx, graphRuntime[string, []*schema.Message]{run: run}, gohanruntime.AgentRun{}) {
			if err != nil {
				t.Fatalf("drive: %v", err)
			}
			if d, ok := ev.(types.Done); ok && d.Reason == types.StopCompleted {
				done = true
			}
		}
		if !done {
			t.Fatal("drive reported no Done")
		}
		if !run.ran {
			t.Error("the graph run never executed")
		}
	})

	t.Run("granularity_reports_turn", func(t *testing.T) {
		m := &scriptGraphModel{}
		spec := gohan.ForeignSpec{
			Request:    gohan.FlowRequest{Name: "graph"},
			Profile:    "p",
			NewRuntime: func() gohanruntime.Runtime { return graphRuntime[string, string]{} },
		}
		s, err := gohan.Build(
			gohan.WithModels(m),
			gohan.WithLimits("graph", types.InteractiveLimits),
			gohan.WithForeignAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("graph")
		if ex.Granularity != "turn" {
			t.Errorf("granularity = %q, want turn", ex.Granularity)
		}
	})
}

// TestGraphFlowAdmission exercises flow.eino-graph-principal-admission on
// a real compiled graph: a principal runs it end to end, a missing
// principal refuses before any node executes.
func TestGraphFlowAdmission(t *testing.T) {
	t.Run("flow.eino-graph-principal-admission", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		m := &scriptGraphModel{chunks: []types.ModelChunk{{Kind: types.DeltaText, Delta: "ok"}}}
		f := FromRunnable[string, string](compileGraphText(t, ctx, m, steps))

		auth := types.WithPrincipal(ctx, types.Principal{Subject: "alice", Tenant: "t1"})
		out, err := f.Invoke(auth, "hi")
		if err != nil {
			t.Fatalf("authorized Invoke: %v", err)
		}
		if out != "ok" {
			t.Fatalf("out = %q, want the scripted model text", out)
		}
		if got := *steps; len(got) != 2 || got[0] != "in" || got[1] != "out" {
			t.Fatalf("executed nodes = %v, want in then out", got)
		}
		if m.calls != 1 {
			t.Errorf("model calls = %d, want one", m.calls)
		}

		denied, err := f.Invoke(ctx, "hi")
		if !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("denied Invoke err = %v, want ErrNoPrincipal", err)
		}
		if denied != "" {
			t.Errorf("denied out = %q, want the zero result", denied)
		}
		if got := *steps; len(got) != 2 {
			t.Fatalf("executed nodes after denial = %v, want the authorized run only", got)
		}
		if m.calls != 1 {
			t.Errorf("model calls after denial = %d, want still one", m.calls)
		}
	})
}

func TestFromRunnableGuards(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("FromRunnable without a runnable: no panic")
		}
	}()
	FromRunnable[string, string](nil)
}

// seedEnvelope mirrors the checkpoint envelope key layout the core decoder
// accepts, so this package seeds one without core internals.
type seedEnvelope struct {
	Version    int       `json:"version"`
	Run        seedRun   `json:"run"`
	Generation uint64    `json:"generation"`
	State      seedState `json:"state"`
}

type seedRun struct {
	RunID             string `json:"RunID"`
	SessionID         string `json:"SessionID"`
	Flow              string `json:"Flow"`
	DefinitionVersion string `json:"DefinitionVersion"`
}

type seedState struct {
	Turn           int    `json:"Turn"`
	HistoryVersion int64  `json:"HistoryVersion"`
	Backend        []byte `json:"Backend,omitempty"`
}

func TestGraphRuntimeDecodeBackend(t *testing.T) {
	t.Run("empty-accepted", func(t *testing.T) {
		rt := graphRuntime[string, string]{}
		if err := rt.DecodeBackend(nil); err != nil {
			t.Fatalf("DecodeBackend(nil) = %v, want accepted", err)
		}
		if err := rt.DecodeBackend([]byte{}); err != nil {
			t.Fatalf("DecodeBackend(empty) = %v, want accepted", err)
		}
	})

	t.Run("bytes-rejected", func(t *testing.T) {
		rt := graphRuntime[string, string]{}
		if err := rt.DecodeBackend([]byte(`{"Version":"eino-v1"}`)); err == nil {
			t.Fatal("DecodeBackend(backend bytes) = nil, want refused")
		}
	})

	t.Run("conversation-resume-native", func(t *testing.T) {
		ctx := context.Background()
		alice := types.Principal{Subject: "alice", Tenant: "t1"}

		seed := func(backend []byte) (gohan.Conversation, types.ResumeToken, *stores.MemoryRuns, *stores.MemoryCheckpoints) {
			t.Helper()
			m := &scriptGraphModel{chunks: []types.ModelChunk{{Kind: types.DeltaText, Delta: "ok"}}}
			flw, ok := FromRunnable[string, string](compileGraphText(t, ctx, m, nil)).(*graphFlow[string, string])
			if !ok {
				t.Fatal("FromRunnable returned an unexpected flow type")
			}
			rt := graphRuntime[string, string]{run: &graphRun[string, string]{f: flw, in: "hi"}}

			runs := stores.NewMemoryRuns()
			cps := stores.NewMemoryCheckpoints()
			sess := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
			stack, err := gohan.Build(
				gohan.WithModels(&scriptGraphModel{}),
				gohan.WithStores(stores.Stores{SessionLog: sess}),
			)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			conv, err := gohan.NewConversation(stack, "chat", rt,
				gohan.WithConversationRuns(runs),
				gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
				gohan.WithConversationCheckpoints(cps),
			)
			if err != nil {
				t.Fatalf("NewConversation: %v", err)
			}
			own := types.WithPrincipal(ctx, alice)
			if _, err := sess.Append(own, "s1", 0, types.Message{
				Role:   types.RoleUser,
				Blocks: []types.Block{types.Text{Text: "hi"}},
			}); err != nil {
				t.Fatalf("seed session: %v", err)
			}
			lease, err := runs.Start(own, stores.Run{
				RunID:       "run-1",
				Flow:        "chat",
				SessionID:   "s1",
				OperationID: "op-1",
			}, stores.LeaseTTL)
			if err != nil {
				t.Fatalf("seed run: %v", err)
			}
			data, err := json.Marshal(seedEnvelope{
				Version:    2,
				Run:        seedRun{RunID: "run-1", SessionID: "s1", Flow: "chat"},
				Generation: 1,
				State:      seedState{Turn: 1, HistoryVersion: 1, Backend: backend},
			})
			if err != nil {
				t.Fatalf("seed envelope: %v", err)
			}
			tok, err := cps.Put(own, stores.Checkpoint{
				RunID:          "run-1",
				SessionID:      "s1",
				Flow:           "chat",
				SchemaVersion:  stores.CurrentSchemaVersion,
				Backend:        rt.Name(),
				BackendVersion: rt.BackendVersion(),
				Reason:         types.Preempted,
				Originator:     alice,
				Data:           data,
				ExpiresAt:      time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatalf("seed checkpoint: %v", err)
			}
			if err := runs.Suspend(own, lease, tok); err != nil {
				t.Fatalf("seed suspend: %v", err)
			}
			return conv, tok, runs, cps
		}

		t.Run("native", func(t *testing.T) {
			conv, tok, _, _ := seed(nil)
			done := false
			for ev, err := range conv.Resume(types.WithPrincipal(ctx, alice), tok, stores.ResumeInput{}) {
				if err != nil {
					t.Fatalf("resume: %v", err)
				}
				if _, ok := ev.(types.Done); ok {
					done = true
				}
			}
			if !done {
				t.Fatal("native resume produced no Done")
			}
		})

		t.Run("foreign-bytes-refused", func(t *testing.T) {
			conv, tok, runs, cps := seed([]byte("stale backend bytes"))
			var got error
			for _, err := range conv.Resume(types.WithPrincipal(ctx, alice), tok, stores.ResumeInput{}) {
				if err != nil {
					got = err
				}
			}
			if !errors.Is(got, types.ErrCheckpointIncompatible) {
				t.Fatalf("resume err = %v, want ErrCheckpointIncompatible", got)
			}
			if _, err := cps.Peek(ctx, tok); err != nil {
				t.Fatalf("peek after refusal = %v, want the token left pending", err)
			}
			run, err := runs.ByID(ctx, "run-1")
			if err != nil {
				t.Fatalf("run by id: %v", err)
			}
			if run.State != stores.Suspended {
				t.Fatalf("run state = %v, want the run left suspended", run.State)
			}
		})
	})
}
