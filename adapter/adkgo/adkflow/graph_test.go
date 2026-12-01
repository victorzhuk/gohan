package adkflow

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
	workflow "google.golang.org/adk/v2/workflow"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	gohanruntime "github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

var testProfile = types.ModelProfile{Name: "p", Version: "v1"}

// guardedModel records the model step and passes the call to the governed
// model unchanged, mirroring the governed decoration the run composes.
type guardedModel struct {
	inner    types.Model
	steps    *[]string
	sinkSeen *bool
}

func (m guardedModel) Profile() types.ModelProfile { return m.inner.Profile() }

func (m guardedModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	*m.steps = append(*m.steps, "model-guard")
	if _, ok := types.SinkFrom(ctx); ok {
		*m.sinkSeen = true
	}
	return m.inner.Generate(ctx, req)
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

// buildGraph wires the governed one-shot graph: model then tools.
func buildGraph(t *testing.T, m types.Model, tool types.Tool) *workflow.Workflow {
	t.Helper()
	mn, err := ModelNode(m)
	if err != nil {
		t.Fatalf("ModelNode: %v", err)
	}
	spec := tool.Spec()
	tn, err := ToolsNode(spec, tool)
	if err != nil {
		t.Fatalf("ToolsNode: %v", err)
	}
	wf, err := workflow.New("swap", []workflow.Edge{
		{From: workflow.Start, To: mn},
		{From: mn, To: tn},
	})
	if err != nil {
		t.Fatalf("workflow.New: %v", err)
	}
	return wf
}

func TestGraphFlow(t *testing.T) {
	t.Run("graph_runs_through_a_real_invocation", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		sinkSeen := false
		m := gohantest.NewScriptedModel(testProfile, gohantest.ToolCall("ping", nil))
		fake := gohantest.NewFakeTool("ping")
		tool := gatedTool{inner: fake, steps: steps}
		wf := buildGraph(t, guardedModel{inner: m, steps: steps, sinkSeen: &sinkSeen}, tool)
		f := FromWorkflow[types.ModelRequest, []types.ToolResult](wf)
		out, err := f.Invoke(types.WithPrincipal(ctx, types.Principal{Subject: "alice", Tenant: "t1"}), types.ModelRequest{})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(out) != 1 {
			t.Fatalf("out = %+v, want one tool result", out)
		}
		if out[0].ID != "ping-1" || out[0].Outcome != types.Succeeded {
			t.Errorf("tool result = %+v, want the ping success result", out[0])
		}
		if got := *steps; len(got) != 3 || got[0] != "model-guard" || got[1] != "gate" || got[2] != "guard" {
			t.Fatalf("chain steps = %v, want model-guard, gate, guard", got)
		}
		if len(m.Requests()) != 1 {
			t.Errorf("model calls = %d, want one", len(m.Requests()))
		}
		if calls := fake.Calls(); len(calls) != 1 {
			t.Errorf("tool calls = %d, want one", len(calls))
		}
		if !sinkSeen {
			t.Error("the governed model never saw the run-scoped sink the runner propagated")
		}
	})

	t.Run("graph_flow_reports_done_from_the_harness", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		m := gohantest.NewScriptedModel(testProfile, gohantest.ToolCall("ping", nil))
		tool := gatedTool{inner: gohantest.NewFakeTool("ping"), steps: steps}
		wf := buildGraph(t, guardedModel{inner: m, steps: steps, sinkSeen: new(bool)}, tool)
		fl, ok := FromWorkflow[types.ModelRequest, []types.ToolResult](wf).(*workflowFlow[types.ModelRequest, []types.ToolResult])
		if !ok {
			t.Fatal("FromWorkflow returned an unexpected flow type")
		}
		run := &graphRun[types.ModelRequest, []types.ToolResult]{f: fl}
		var done bool
		for ev, err := range gohan.Drive(ctx, graphRuntime[types.ModelRequest, []types.ToolResult]{run: run}, gohanruntime.AgentRun{}) {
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

	t.Run("ungoverned_component_reported", func(t *testing.T) {
		raw := workflow.NewFunctionNode("raw", func(_ agent.Context, _ any) (string, error) {
			return "", nil
		}, workflow.NodeConfig{})
		wf, err := workflow.New("", []workflow.Edge{{From: workflow.Start, To: raw}})
		if err != nil {
			t.Fatalf("workflow.New: %v", err)
		}
		msgs := Check(wf)
		if len(msgs) != 1 {
			t.Fatalf("Check = %+v, want exactly the raw node reported", msgs)
		}
		if !strings.Contains(msgs[0], `"raw"`) {
			t.Errorf("message = %q, want the raw node named", msgs[0])
		}
		m := gohantest.NewScriptedModel(testProfile, gohantest.Text("ok"))
		gn, err := ModelNode(m)
		if err != nil {
			t.Fatalf("ModelNode: %v", err)
		}
		gw, err := workflow.New("", []workflow.Edge{{From: workflow.Start, To: gn}})
		if err != nil {
			t.Fatalf("workflow.New: %v", err)
		}
		if msgs := Check(gw); len(msgs) != 0 {
			t.Errorf("Check(governed) = %+v, want no messages", msgs)
		}
	})

	t.Run("construction_refusals", func(t *testing.T) {
		if _, err := ModelNode(nil); err == nil {
			t.Error("ModelNode(nil): no refusal")
		}
		if _, err := ToolsNode(types.ToolSpec{Name: "ping"}); err == nil {
			t.Error("ToolsNode without tools: no refusal")
		}
		if _, err := ToolsNode(types.ToolSpec{Name: "ping"}, gohantest.NewFakeTool("pong")); err == nil {
			t.Error("ToolsNode with a mismatched name: no refusal")
		}
		if _, err := ToolsNode(types.ToolSpec{Name: "ping"}, nil); err == nil {
			t.Error("ToolsNode with a nil tool: no refusal")
		}
	})
}

// hangingNode stalls its Run on a channel receive until the probe context
// cancels or the test releases it, so no goroutine outlives the test.
type hangingNode struct {
	workflow.BaseNode
	release chan struct{}
}

func (n *hangingNode) Run(ctx agent.Context, _ any) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		select {
		case <-ctx.Done():
			yield(nil, ctx.Err())
		case <-n.release:
			yield(nil, errors.New("adkflow: hanging node released"))
		}
	}
}

// ignoringNode stalls its Run on a channel receive without watching the
// probe context, so cancellation cannot end its run and Check abandons the
// probe goroutine at the deadline.
type ignoringNode struct {
	workflow.BaseNode
	release chan struct{}
}

func (n *ignoringNode) Run(_ agent.Context, _ any) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		<-n.release
		yield(nil, errors.New("adkflow: ignoring node released"))
	}
}

func TestFoldChunk(t *testing.T) {
	t.Run("preview_and_reasoning_folds_one_complete_tool_use", func(t *testing.T) {
		var msg types.Message
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap"}})
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaReasoning, Delta: "thinking"})
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap", Args: jsontext.Value(`{"a":1}`)}})
		if len(msg.Blocks) != 1 {
			t.Fatalf("Blocks = %d, want one tool use", len(msg.Blocks))
		}
		use, ok := msg.Blocks[0].(types.ToolUse)
		if !ok {
			t.Fatalf("Blocks[0] = %T, want types.ToolUse", msg.Blocks[0])
		}
		if use.ID != "c1" || string(use.Args) != `{"a":1}` {
			t.Errorf("tool use = %s(%s), want the complete call", use.ID, use.Args)
		}
	})

	t.Run("runtime.adkflow-tool-use-block-identity", func(t *testing.T) {
		var msg types.Message
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap", Args: jsontext.Value(`{"a":`)}})
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "swap", Args: jsontext.Value(`{"a":1}`)}})
		foldChunk(&msg, types.ModelChunk{ToolUse: &types.ToolUse{ID: "c2", Name: "swap"}})
		if len(msg.Blocks) != 2 {
			t.Fatalf("Blocks = %d, want one block per call id", len(msg.Blocks))
		}
		first, ok := msg.Blocks[0].(types.ToolUse)
		if !ok || first.ID != "c1" || string(first.Args) != `{"a":1}` {
			t.Errorf("Blocks[0] = %#v, want the complete c1 call", msg.Blocks[0])
		}
		second, ok := msg.Blocks[1].(types.ToolUse)
		if !ok || second.ID != "c2" {
			t.Errorf("Blocks[1] = %#v, want the c2 call", msg.Blocks[1])
		}
	})

	t.Run("text_delta_folds_one_text_block", func(t *testing.T) {
		var msg types.Message
		foldChunk(&msg, types.ModelChunk{Kind: types.DeltaText, Delta: "hi"})
		if len(msg.Blocks) != 1 {
			t.Fatalf("Blocks = %d, want one text block", len(msg.Blocks))
		}
		text, ok := msg.Blocks[0].(types.Text)
		if !ok || text.Text != "hi" {
			t.Errorf("Blocks[0] = %#v, want Text{hi}", msg.Blocks[0])
		}
	})
}

func TestCheckProbeDeadline(t *testing.T) {
	t.Run("stalled_probe_reports_why_it_stopped", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		hang := &hangingNode{
			BaseNode: workflow.NewBaseNode("raw-hang", "stalls on a channel receive", workflow.NodeConfig{}),
			release:  release,
		}
		wf, err := workflow.New("", []workflow.Edge{{From: workflow.Start, To: hang}})
		if err != nil {
			t.Fatalf("workflow.New: %v", err)
		}
		start := time.Now()
		msgs := Check(wf)
		if elapsed := time.Since(start); elapsed > 2*checkProbeTimeout {
			t.Fatalf("Check returned after %s, past the probe deadline", elapsed)
		}
		stopped := false
		for _, m := range msgs {
			if strings.Contains(m, "check probe stopped") {
				stopped = true
			}
		}
		if !stopped {
			t.Errorf("Check = %+v, want a probe-stopped message", msgs)
		}
	})

	t.Run("runtime.adkflow-check-probe-deadline", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		wf, err := workflow.New("", []workflow.Edge{{From: workflow.Start, To: &ignoringNode{
			BaseNode: workflow.NewBaseNode("raw-ignorer", "ignores cancellation", workflow.NodeConfig{}),
			release:  release,
		}}})
		if err != nil {
			t.Fatalf("workflow.New: %v", err)
		}
		orig := checkProbeTimeout
		checkProbeTimeout = 50 * time.Millisecond
		defer func() { checkProbeTimeout = orig }()
		type probeResult struct {
			msgs    []string
			elapsed time.Duration
		}
		start := time.Now()
		returned := make(chan probeResult, 1)
		go func() {
			msgs := Check(wf)
			returned <- probeResult{msgs, time.Since(start)}
		}()
		select {
		case r := <-returned:
			if r.elapsed > 2*time.Second {
				t.Fatalf("Check returned after %s, past the deadline", r.elapsed)
			}
			timedOut := false
			for _, m := range r.msgs {
				if strings.Contains(m, "deadline exceeded") {
					timedOut = true
				}
			}
			if !timedOut {
				t.Fatalf("Check = %+v, want a deadline-exceeded message", r.msgs)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Check did not return within 2s of the probe deadline")
		}
	})
}

// TestCheckEntryInput proves the probe entry consumes the caller's input: a
// tool-use seed runs the tools node clean, and the zero seed stops the probe.
func TestCheckEntryInput(t *testing.T) {
	t.Run("runtime.adkflow-check-entry-input", func(t *testing.T) {
		tool := gohantest.NewFakeTool("ping")
		tn, err := ToolsNode(tool.Spec(), tool)
		if err != nil {
			t.Fatalf("ToolsNode: %v", err)
		}
		wf, err := workflow.New("", []workflow.Edge{{From: workflow.Start, To: tn}})
		if err != nil {
			t.Fatalf("workflow.New: %v", err)
		}
		if msgs := Check(wf, types.ToolUse{ID: "t1", Name: "ping", Args: jsontext.Value(`{}`)}); len(msgs) != 0 {
			t.Fatalf("Check with a tool-use seed = %+v, want no messages", msgs)
		}
		msgs := Check(wf)
		stopped := false
		for _, m := range msgs {
			if strings.Contains(m, "check probe stopped") {
				stopped = true
			}
		}
		if !stopped {
			t.Fatalf("Check with the zero seed = %+v, want a probe-stopped message", msgs)
		}
	})
}

// TestGraphFlowAdmission exercises flow.adk-graph-principal-admission on a
// real workflow graph: a principal runs it end to end, a missing principal
// refuses before any node executes.
func TestGraphFlowAdmission(t *testing.T) {
	t.Run("flow.adk-graph-principal-admission", func(t *testing.T) {
		ctx := context.Background()
		steps := &[]string{}
		m := gohantest.NewScriptedModel(testProfile, gohantest.ToolCall("ping", nil))
		fake := gohantest.NewFakeTool("ping")
		tool := gatedTool{inner: fake, steps: steps}
		wf := buildGraph(t, guardedModel{inner: m, steps: steps, sinkSeen: new(bool)}, tool)
		f := FromWorkflow[types.ModelRequest, []types.ToolResult](wf)

		auth := types.WithPrincipal(ctx, types.Principal{Subject: "alice", Tenant: "t1"})
		out, err := f.Invoke(auth, types.ModelRequest{})
		if err != nil {
			t.Fatalf("authorized Invoke: %v", err)
		}
		if len(out) != 1 || out[0].ID != "ping-1" || out[0].Outcome != types.Succeeded {
			t.Fatalf("out = %+v, want one successful ping result", out)
		}
		if got := *steps; len(got) != 3 || got[0] != "model-guard" || got[1] != "gate" || got[2] != "guard" {
			t.Fatalf("chain steps = %v, want model-guard, gate, guard", got)
		}
		if calls := fake.Calls(); len(calls) != 1 {
			t.Fatalf("tool calls = %d, want one", len(calls))
		}

		denied, err := f.Invoke(ctx, types.ModelRequest{})
		if !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("denied Invoke err = %v, want ErrNoPrincipal", err)
		}
		if denied != nil {
			t.Errorf("denied out = %+v, want no result", denied)
		}
		if got := *steps; len(got) != 3 {
			t.Fatalf("chain steps after denial = %v, want the authorized run only", got)
		}
		if calls := fake.Calls(); len(calls) != 1 {
			t.Errorf("tool calls after denial = %d, want still one", len(calls))
		}
	})
}

var graphRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

const graphSeedEnvelopeVersion = 2

// graphSeedEnvelope carries the envelope keys the resume decoder reads;
// the JSON tags match the shape core marshals, so a plain encode
// round-trips through its decode.
type graphSeedEnvelope struct {
	Version    int                `json:"version"`
	Run        types.RunInfo      `json:"run"`
	Generation uint64             `json:"generation"`
	State      gohanruntime.State `json:"state"`
}

// seedGraphResume stores one suspended graph run on run-1 whose envelope
// state backend is backend, and returns the conversation that resumes it.
func seedGraphResume(t *testing.T, backend []byte) (gohan.Conversation, *stores.MemoryRuns, *stores.MemoryCheckpoints, types.ResumeToken) {
	t.Helper()
	m := gohantest.NewScriptedModel(testProfile, gohantest.ToolCall("ping", nil))
	sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
	cps := stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom), stores.WithMemoryCheckpointRuns(runs))
	stack, err := gohan.Build(
		gohan.WithModels(m),
		gohan.WithLimitBaseline(graphRunLimits),
		gohan.WithStores(stores.Stores{
			SessionLog:  sessions,
			Runs:        runs,
			Checkpoints: cps,
		}),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	steps := &[]string{}
	tool := gatedTool{inner: gohantest.NewFakeTool("ping"), steps: steps}
	wf := buildGraph(t, guardedModel{inner: m, steps: steps, sinkSeen: new(bool)}, tool)
	fl, ok := FromWorkflow[types.ModelRequest, []types.ToolResult](wf).(*workflowFlow[types.ModelRequest, []types.ToolResult])
	if !ok {
		t.Fatal("FromWorkflow returned an unexpected flow type")
	}
	g := graphRuntime[types.ModelRequest, []types.ToolResult]{run: &graphRun[types.ModelRequest, []types.ToolResult]{f: fl}}
	conv, err := gohan.NewConversation(stack, "chat", g,
		gohan.WithConversationRuns(runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		gohan.WithConversationCheckpoints(cps),
	)
	if err != nil {
		t.Fatalf("conversation: %v", err)
	}

	const sessionID = "s1"
	alice := types.Principal{Subject: "alice", Tenant: "t1", Scopes: []string{"flow:run"}}
	ownCtx := types.WithPrincipal(context.Background(), alice)
	if _, err := sessions.Append(ownCtx, sessionID, 0, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "hi"}},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	lease, err := runs.Start(ownCtx, stores.Run{
		RunID:       "run-1",
		Flow:        "chat",
		SessionID:   sessionID,
		OperationID: "op-1",
	}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
	data, err := json.Marshal(graphSeedEnvelope{
		Version: graphSeedEnvelopeVersion,
		Run: types.RunInfo{
			RunID:             "run-1",
			SessionID:         sessionID,
			Flow:              "chat",
			DefinitionVersion: "1",
		},
		Generation: 1,
		State:      gohanruntime.State{Turn: 1, HistoryVersion: 1, Backend: backend},
	})
	if err != nil {
		t.Fatalf("encode seed envelope: %v", err)
	}
	tok, err := cps.Put(ownCtx, stores.Checkpoint{
		RunID:          "run-1",
		SessionID:      sessionID,
		Flow:           "chat",
		SchemaVersion:  stores.CurrentSchemaVersion,
		Backend:        g.Name(),
		BackendVersion: g.BackendVersion(),
		Reason:         types.Preempted,
		Originator:     alice,
		Data:           data,
		ExpiresAt:      time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("seed checkpoint: %v", err)
	}
	if err := runs.Suspend(ownCtx, lease, tok); err != nil {
		t.Fatalf("seed suspend: %v", err)
	}
	return conv, runs, cps, tok
}

func TestGraphRuntimeDecodeBackend(t *testing.T) {
	var g graphRuntime[types.ModelRequest, []types.ToolResult]

	t.Run("empty-accepted", func(t *testing.T) {
		if err := g.DecodeBackend(nil); err != nil {
			t.Fatalf("DecodeBackend(nil) = %v, want accepted", err)
		}
		if err := g.DecodeBackend([]byte{}); err != nil {
			t.Fatalf("DecodeBackend(empty) = %v, want accepted", err)
		}
	})

	t.Run("bytes-rejected", func(t *testing.T) {
		err := g.DecodeBackend([]byte("stale"))
		if err == nil {
			t.Fatal("DecodeBackend(bytes) accepted a foreign checkpoint")
		}
		if !strings.Contains(err.Error(), "graph runtime carries no backend checkpoint") {
			t.Fatalf("error = %v, want the graph refusal", err)
		}
	})

	t.Run("conversation-resume-native", func(t *testing.T) {
		alice := types.Principal{Subject: "alice", Tenant: "t1", Scopes: []string{"flow:run"}}
		resumeCtx := types.WithPrincipal(context.Background(), alice)

		t.Run("native", func(t *testing.T) {
			conv, _, _, tok := seedGraphResume(t, nil)
			var done types.Done
			for ev, err := range conv.Resume(resumeCtx, tok, gohan.Continue()) {
				if err != nil {
					t.Fatalf("resume: %v", err)
				}
				if d, ok := ev.(types.Done); ok {
					done = d
				}
			}
			if done.Reason != types.StopCompleted {
				t.Fatalf("done = %+v, want completed", done)
			}
		})

		t.Run("backend-bytes-refused", func(t *testing.T) {
			conv, runs, cps, tok := seedGraphResume(t, []byte("stale"))
			var got error
			for _, err := range conv.Resume(resumeCtx, tok, gohan.Continue()) {
				if err != nil {
					got = err
				}
			}
			if !errors.Is(got, types.ErrCheckpointIncompatible) {
				t.Fatalf("resume err = %v, want ErrCheckpointIncompatible", got)
			}
			row, err := runs.ByID(context.Background(), "run-1")
			if err != nil {
				t.Fatalf("run by id: %v", err)
			}
			if row.State != stores.Suspended {
				t.Fatalf("run state = %v, want suspended", row.State)
			}
			// ResumeReady lists consumed records only; a refused decision
			// never consumed, so the token stays inspectable instead.
			if _, err := cps.Peek(context.Background(), tok); err != nil {
				t.Fatalf("pending token peek: %v", err)
			}
		})
	})
}
