// Package adkflow presents google.golang.org/adk/v2 workflow graphs as
// governed gohan flows.
package adkflow

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"runtime"
	"strings"
	"sync"
	"weak"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	workflow "google.golang.org/adk/v2/workflow"
	"google.golang.org/genai"

	gohan "github.com/victorzhuk/gohan/core"
	gohanruntime "github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// graphCheckpointVersion is the checkpoint envelope version the graph
// runtime writes into State.Backend. A stored checkpoint under a different
// version makes the harness resume plan refuse a graph flow.
const graphCheckpointVersion = "adk-graph-v1"

// ErrNotSuspendable reports a Resume on a flow the harness resume path does
// not own. Graph flows resume through the conversation that registered
// them, never through the standalone flow value.
var ErrNotSuspendable = errors.New("adkflow: graph flow is not suspendable")

// ErrUnverifiedGraph reports a graph whose governance could not be
// verified, either at construction or at export.
var ErrUnverifiedGraph = errors.New("adkflow: graph governance could not be verified")

// stamps records builder-produced workflows by weak pointer so Check and
// FromWorkflow can tell a governed graph from a foreign one.
var stamps sync.Map // weak.Pointer[workflow.Workflow] -> struct{}

// ModelNode builds a workflow node whose work is one governed model call.
// The governed model owns its request assembly and its canonical chain, so
// the guard stays inside the node and the caller's ctx reaches the governed
// Generate unchanged, keeping the run-scoped sink and the limits ledger
// live. The node consumes a types.ModelRequest and produces a types.Message
// carrying every block the model pass emitted. A nil model fails
// construction.
func ModelNode(m types.Model) (workflow.Node, error) {
	if m == nil {
		return nil, errors.New("adkflow: model node without a model")
	}
	n := &modelNode{
		BaseNode: workflow.NewBaseNode("gohan-model", "one governed model call", workflow.NodeConfig{}),
		m:        m,
	}
	return n, nil
}

type modelNode struct {
	workflow.BaseNode
	m types.Model
}

func (n *modelNode) Run(ctx agent.Context, input any) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		req, ok := input.(types.ModelRequest)
		if !ok {
			yield(nil, fmt.Errorf("adkflow: model node %q wants a types.ModelRequest, got %T", n.Name(), input))
			return
		}
		var msg types.Message
		for chunk, err := range n.m.Generate(ctx, req) {
			if err != nil {
				yield(nil, err)
				return
			}
			foldChunk(&msg, chunk)
		}
		ev := session.NewEvent(ctx, ctx.InvocationID())
		ev.Output = msg
		yield(ev, nil)
	}
}

// foldChunk folds one governed model chunk into the message under
// construction. Identity-only streaming previews carry no executable args;
// the complete call arrives later and replaces the block it previews, so a
// stream folds at most one block per call id.
func foldChunk(msg *types.Message, chunk types.ModelChunk) {
	if chunk.ToolUse == nil {
		if chunk.Kind == types.DeltaText && chunk.Delta != "" {
			msg.Blocks = append(msg.Blocks, types.Text{Text: chunk.Delta})
		}
		return
	}
	if chunk.Kind == types.DeltaToolArgs && len(chunk.ToolUse.Args) == 0 {
		return
	}
	for i := range msg.Blocks {
		use, ok := msg.Blocks[i].(types.ToolUse)
		if ok && use.ID != "" && use.ID == chunk.ToolUse.ID {
			msg.Blocks[i] = *chunk.ToolUse
			return
		}
	}
	msg.Blocks = append(msg.Blocks, *chunk.ToolUse)
}

// ToolsNode builds a workflow node that runs the named governed tool.
// Every call the node makes runs through the tool's governed Call, so the
// round trip traverses the same chains the native runtime runs. The node
// consumes a types.ToolUse or a types.Message (every tool use block runs)
// and produces the tool results in call order. An empty tool list, a nil
// tool, or a spec naming no tool in the governed set fails construction.
func ToolsNode(spec types.ToolSpec, tools ...types.Tool) (workflow.Node, error) {
	if len(tools) == 0 {
		return nil, errors.New("adkflow: tools node without tools")
	}
	var match types.Tool
	for _, t := range tools {
		if t == nil {
			return nil, errors.New("adkflow: nil tool in tools node")
		}
		if t.Spec().Name == spec.Name {
			match = t
		}
	}
	if match == nil {
		return nil, fmt.Errorf("adkflow: tools node %q: no tool named %q in the governed set", spec.Name, spec.Name)
	}
	n := &toolsNode{
		BaseNode: workflow.NewBaseNode("gohan-tools", "one governed tool call", workflow.NodeConfig{}),
		t:        match,
	}
	return n, nil
}

type toolsNode struct {
	workflow.BaseNode
	t types.Tool
}

type governedCtx struct {
	agent.Context
	vals context.Context
}

func (c governedCtx) Value(k any) any { return c.vals.Value(k) }

func withToolUse(ctx agent.Context, use types.ToolUse) context.Context {
	return governedCtx{Context: ctx, vals: types.WithToolUse(ctx, use)}
}

func (n *toolsNode) Run(ctx agent.Context, input any) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		uses, err := toolUses(input)
		if err != nil {
			yield(nil, err)
			return
		}
		res := make([]types.ToolResult, 0, len(uses))
		for _, use := range uses {
			if use.Name != "" && use.Name != n.t.Spec().Name {
				yield(nil, fmt.Errorf("adkflow: tools node %q got call for %q", n.t.Spec().Name, use.Name))
				return
			}
			use.Name = n.t.Spec().Name
			r, err := n.t.Call(withToolUse(ctx, use), use.Args)
			if err != nil {
				yield(nil, err)
				return
			}
			r.ID = use.ID
			res = append(res, r)
		}
		ev := session.NewEvent(ctx, ctx.InvocationID())
		ev.Output = res
		yield(ev, nil)
	}
}

// toolUses extracts the calls one node activation runs. A types.ToolUse is
// one call; a types.Message contributes every tool use block it carries.
func toolUses(input any) ([]types.ToolUse, error) {
	switch in := input.(type) {
	case types.ToolUse:
		return []types.ToolUse{in}, nil
	case *types.ToolUse:
		if in == nil {
			return nil, errors.New("adkflow: tools node got a nil tool use")
		}
		return []types.ToolUse{*in}, nil
	case types.Message:
		var uses []types.ToolUse
		for _, b := range in.Blocks {
			if u, ok := b.(types.ToolUse); ok {
				uses = append(uses, u)
			}
		}
		return uses, nil
	case nil:
		return nil, errors.New("adkflow: tools node without a tool use input")
	default:
		return nil, fmt.Errorf("adkflow: tools node wants a types.ToolUse or types.Message, got %T", input)
	}
}

// NewWorkflow builds a workflow from builder-produced nodes. Every edge
// endpoint must be a *modelNode, a *toolsNode or workflow.Start; any other
// node fails construction with ErrUnverifiedGraph and nothing runs. The
// returned workflow carries the builder stamp FromWorkflow requires.
func NewWorkflow(name string, edges []workflow.Edge, opts ...workflow.Option) (*workflow.Workflow, error) {
	if issues := auditEdges(edges); len(issues) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrUnverifiedGraph, strings.Join(issues, "; "))
	}
	wf, err := workflow.New(name, edges, opts...)
	if err != nil {
		return nil, err
	}
	key := weak.Make(wf)
	stamps.Store(key, struct{}{})
	runtime.AddCleanup(wf, func(k weak.Pointer[workflow.Workflow]) {
		stamps.Delete(k)
	}, key)
	return wf, nil
}

func auditEdges(edges []workflow.Edge) []string {
	seen := make(map[workflow.Node]struct{}, len(edges)*2)
	var issues []string
	for _, edge := range edges {
		for _, n := range [2]workflow.Node{edge.From, edge.To} {
			if n == nil || n == workflow.Start {
				continue
			}
			if _, ok := seen[n]; ok {
				continue
			}
			seen[n] = struct{}{}
			switch n.(type) {
			case *modelNode, *toolsNode:
			default:
				issues = append(issues, fmt.Sprintf("node %q (%T) is not built by adkflow.ModelNode or adkflow.ToolsNode", n.Name(), n))
			}
		}
	}
	return issues
}

// FromWorkflow presents a constructed adk-go workflow as a gohan Flow. One
// Step is one whole graph run, so Drive owns the limits, the events, the
// journal, checkpoint publication, preemption and Done. Invoke requires a
// principal and refuses with types.ErrNoPrincipal before any node runs. A
// workflow not built by NewWorkflow fails closed: Invoke refuses with
// ErrUnverifiedGraph before the principal check and before any node runs.
func FromWorkflow[In, Out any](wf *workflow.Workflow) gohan.Flow[In, Out] {
	if wf == nil {
		panic("adkflow: FromWorkflow without a workflow")
	}
	if _, ok := stamps.Load(weak.Make(wf)); !ok {
		return &unverifiedFlow[In, Out]{err: fmt.Errorf("%w: workflow was not built by adkflow.NewWorkflow", ErrUnverifiedGraph)}
	}
	return &workflowFlow[In, Out]{wf: wf}
}

// unverifiedFlow is the FromWorkflow flow for a workflow NewWorkflow did
// not build. Invoke fails before the principal check and before any node runs.
type unverifiedFlow[In, Out any] struct {
	err error
}

func (f *unverifiedFlow[In, Out]) Invoke(context.Context, In) (Out, error) {
	var out Out
	return out, f.err
}

func (f *unverifiedFlow[In, Out]) Resume(context.Context, types.ResumeToken, stores.ResumeInput) (Out, error) {
	var out Out
	return out, ErrNotSuspendable
}

// workflowFlow is the FromWorkflow flow value. Per-run state lives on the
// graphRun the invocation creates, so one flow value serves concurrent
// invocations.
type workflowFlow[In, Out any] struct {
	wf *workflow.Workflow
}

func (f *workflowFlow[In, Out]) Invoke(ctx context.Context, in In) (Out, error) {
	var out Out
	if _, ok := types.PrincipalFrom(ctx); !ok {
		return out, types.ErrNoPrincipal
	}
	run := &graphRun[In, Out]{f: f, in: in}
	for _, err := range f.drive(ctx, run) {
		if err != nil {
			return out, err
		}
	}
	return run.out, nil
}

func (f *workflowFlow[In, Out]) Resume(context.Context, types.ResumeToken, stores.ResumeInput) (Out, error) {
	var out Out
	return out, ErrNotSuspendable
}

func (f *workflowFlow[In, Out]) drive(ctx context.Context, run *graphRun[In, Out]) iter.Seq2[types.Event, error] {
	return func(yield func(types.Event, error) bool) {
		for ev, err := range gohan.Drive(ctx, graphRuntime[In, Out]{run: run}, gohanruntime.AgentRun{}) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

// graphRun is one invocation's per-run state.
type graphRun[In, Out any] struct {
	f   *workflowFlow[In, Out]
	in  In
	out Out
	ran bool
}

// graphRuntime adapts one graph run to the Runtime vocabulary Drive
// consumes. One Step is one whole graph run, so the granularity is Turn,
// and the runtime declares the graph flow kind and checkpoint version the
// harness resume plan reads.
type graphRuntime[In, Out any] struct {
	run *graphRun[In, Out]
}

func (graphRuntime[In, Out]) Name() string { return "adk-graph" }

func (graphRuntime[In, Out]) Granularity() gohanruntime.StepGranularity {
	return gohanruntime.GranularityTurn
}

// FlowKind declares the graph-flow resume kind: a graph flow refuses a
// foreign BackendVersion instead of replaying it.
func (graphRuntime[In, Out]) FlowKind() stores.FlowKind { return stores.FlowGraph }

// BackendVersion reports the checkpoint envelope version this runtime
// writes into State.Backend.
func (graphRuntime[In, Out]) BackendVersion() string { return graphCheckpointVersion }

// DecodeBackend accepts a backend-less checkpoint. A graph run writes no
// backend bytes, so any bytes belong to another backend.
func (graphRuntime[In, Out]) DecodeBackend(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	return fmt.Errorf("adkflow: graph runtime carries no backend checkpoint, got %d bytes", len(b))
}

func (graphRuntime[In, Out]) Start(_ context.Context, _ gohanruntime.AgentRun) (gohanruntime.State, error) {
	return gohanruntime.State{}, nil
}

func (r graphRuntime[In, Out]) Step(ctx context.Context, st gohanruntime.State) (gohanruntime.State, []types.Event, gohanruntime.Status, error) {
	run := r.run
	if run.ran {
		return st, nil, gohanruntime.DoneStatus, nil
	}
	run.ran = true
	last, err := run.f.run(ctx, any(run.in))
	if err != nil {
		return st, nil, gohanruntime.DoneStatus, err
	}
	out, ok := last.(Out)
	if !ok {
		return st, nil, gohanruntime.DoneStatus, fmt.Errorf("adkflow: graph output is %T, want %T", last, out)
	}
	run.out = out
	return st, nil, gohanruntime.DoneStatus, nil
}

// probeMessage is the user message every internal runner invocation
// carries. The graph input travels through the Run closure, not through
// the message, so the text is only a placeholder the runner requires.
var probeMessage = &genai.Content{Parts: []*genai.Part{{Text: "adkflow"}}}

// run drives one graph run through a real adk runner. The runner builds
// the genuine InvocationContext the workflow engine requires; the graph
// input reaches the root node through the agent Run closure.
func (f *workflowFlow[In, Out]) run(ctx context.Context, in any) (any, error) {
	ag, err := agent.New(agent.Config{
		Name: "adkflow",
		Run: func(ic agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return f.wf.RunNode(agent.Promote(ic), in)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("adkflow: graph agent: %w", err)
	}
	rn, err := runner.NewInMemory("adkflow", ag)
	if err != nil {
		return nil, fmt.Errorf("adkflow: graph runner: %w", err)
	}
	var last any
	for ev, err := range rn.Run(ctx, "adkflow", "run", probeMessage, agent.RunConfig{}) {
		if err != nil {
			return last, err
		}
		if ev != nil && ev.Output != nil {
			last = ev.Output
		}
	}
	return last, nil
}

// Check reports whether a workflow came from NewWorkflow. A nil workflow
// reports one message. A workflow without the NewWorkflow stamp reports one
// message naming ErrUnverifiedGraph. A stamped workflow reports nil. The
// optional entry input is ignored; Check never executes a node.
func Check(wf *workflow.Workflow, _ ...any) []string {
	if wf == nil {
		return []string{"adkflow: workflow is nil"}
	}
	if _, ok := stamps.Load(weak.Make(wf)); !ok {
		return []string{fmt.Sprintf("%v: workflow was not built by adkflow.NewWorkflow", ErrUnverifiedGraph)}
	}
	return nil
}
