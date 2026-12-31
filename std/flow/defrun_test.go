package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// fakeLang resolves each expression source to a fixed value.
type fakeLang struct {
	vals map[string]flowdef.Value
}

func (l fakeLang) Name() string { return "fake" }

func (l fakeLang) Capabilities() flowdef.Capability {
	return flowdef.Deterministic | flowdef.StepLimit
}

func (l fakeLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	if src == "ctx" {
		return ctxErrProgram{}, nil
	}
	v, ok := l.vals[src]
	if !ok {
		return nil, fmt.Errorf("no program for %q", src)
	}
	return fixedProgram{v: v}, nil
}

// fixedProgram returns its fixed value for every evaluation.
type fixedProgram struct{ v flowdef.Value }

func (p fixedProgram) Eval(context.Context, flowdef.Data, flowdef.ExprBudget) (flowdef.Value, error) {
	return p.v, nil
}

func (p fixedProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

func testStack(t *testing.T) *gohan.Stack {
	t.Helper()
	s, err := testBuild()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

func TestDefinitionPureVerbs(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{
		"init":     flowdef.Data{"ticket": "t-1"},
		"state":    flowdef.Data{"stage": "queued"},
		"branch":   "go",
		"go":       flowdef.Data{"beats": 3},
		"fallback": flowdef.Data{"recovered": true},
	}}
	def := flowdef.Definition{Name: "pure", Steps: []flowdef.Step{
		{ID: "open", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "init"}},
		{ID: "seq", Kind: flowdef.StepDo, Do: []flowdef.Step{
			{ID: "stage", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "state"}},
		}},
		{ID: "loop", Kind: flowdef.StepFor, For: &flowdef.ForStep{Max: 3, Body: []flowdef.Step{
			{ID: "beat", Kind: flowdef.StepSwitch, Switch: &flowdef.SwitchStep{
				Expr: "branch",
				Cases: []flowdef.Case{
					{Match: "hold", Body: []flowdef.Step{
						{ID: "held", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "held"}},
					}},
					{Match: "go", Body: []flowdef.Step{
						{ID: "mark", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "go"}},
					}},
				},
			}},
		}}},
		{ID: "quiet", Kind: flowdef.StepSwitch, Switch: &flowdef.SwitchStep{
			Expr: "branch",
			Cases: []flowdef.Case{
				{Match: "stop", Body: []flowdef.Step{
					{ID: "stopped", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "stop"}},
				}},
			},
		}},
		{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
			Body:  []flowdef.Step{{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "boom"}}},
			Catch: []flowdef.Step{{ID: "saved", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "fallback"}}},
		}},
	}}
	f, err := Compile(def, OnStack(s), WithExprLang(lang))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	got, err := f.Invoke(gohanctx(), flowdef.Data{})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	want := flowdef.Data{"ticket": "t-1", "stage": "queued", "beats": 3, "recovered": true}
	if len(got) != len(want) {
		t.Fatalf("data = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("data[%q] = %v, want %v", k, got[k], v)
		}
	}
}

func TestDefinitionRaise(t *testing.T) {
	s := testStack(t)
	def := flowdef.Definition{Name: "angry", Steps: []flowdef.Step{
		{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "no"}},
	}}
	f, err := Compile(def, OnStack(s))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	_, err = f.Invoke(gohanctx(), flowdef.Data{})
	if err == nil || !strings.Contains(err.Error(), `step "boom" raised: no`) {
		t.Fatalf("err = %v, want the raise message naming the step", err)
	}
}

func TestDefinitionForZeroRefused(t *testing.T) {
	s := testStack(t)
	def := flowdef.Definition{Name: "zero", Steps: []flowdef.Step{
		{ID: "loop", Kind: flowdef.StepFor, For: &flowdef.ForStep{Max: 0, Body: []flowdef.Step{
			{ID: "beat", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "never"}},
		}}},
	}}
	_, err := Compile(def, OnStack(s))
	if err == nil || !strings.Contains(err.Error(), "for.max must be positive") {
		t.Fatalf("err = %v, want the for.max refusal", err)
	}
}

func TestDefinitionExpressions(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{
		"pick":  "left",
		"merge": flowdef.Data{"seen": true},
		"wrap":  flowdef.Data{"from": "output"},
	}}
	def := flowdef.Definition{Name: "expr", Steps: []flowdef.Step{
		{ID: "route", Kind: flowdef.StepSwitch, Switch: &flowdef.SwitchStep{
			Expr: "pick",
			Cases: []flowdef.Case{
				{Match: "left", Body: []flowdef.Step{
					{ID: "went", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "merge"}},
				}},
				{Match: "right", Body: []flowdef.Step{
					{ID: "stopped", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "right"}},
				}},
			},
		}},
		{ID: "sealed", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "wrap"}, Output: "wrap"},
	}}
	f, err := Compile(def, OnStack(s), WithExprLang(lang))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	got, err := f.Invoke(gohanctx(), flowdef.Data{})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	want := flowdef.Data{"seen": true, "from": "output"}
	if len(got) != len(want) {
		t.Fatalf("data = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("data[%q] = %v, want %v", k, got[k], v)
		}
	}
}

func TestDefinitionExpressionWithoutLang(t *testing.T) {
	s := testStack(t)
	def := flowdef.Definition{Name: "nolang", Steps: []flowdef.Step{
		{ID: "needs", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "x"}},
	}}
	_, err := Compile(def, OnStack(s))
	if err == nil || !strings.Contains(err.Error(), `step "needs"`) {
		t.Fatalf("err = %v, want the refusal naming the step", err)
	}
}

// recordedToolCall captures the identity and the approval the executor
// injected into one governed call.
type recordedToolCall struct {
	use         types.ToolUse
	approval    types.StepApproval
	hasApproval bool
	args        string
}

// recordingTool is a fake types.Tool that records every governed call.
// err suspends every call the approved map does not settle, the way the
// gate replays an approved receipt.
type recordingTool struct {
	name     string
	err      error
	approved map[string]bool

	mu    sync.Mutex
	calls []recordedToolCall
}

func (t *recordingTool) Spec() types.ToolSpec { return types.ToolSpec{Name: t.name} }

func (t *recordingTool) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := recordedToolCall{args: string(args)}
	if use, ok := types.ToolUseFrom(ctx); ok {
		rec.use = use
	}
	if a, ok := types.StepApprovalFrom(ctx); ok {
		rec.approval = a
		rec.hasApproval = true
	}
	t.calls = append(t.calls, rec)
	if t.err != nil && !t.approved[rec.use.ID] {
		// The governed gate reports its ask as the signal's payload.
		return types.ToolResult{}, &types.SuspendError{
			Reason:  t.err.(*types.SuspendError).Reason,
			Payload: []types.ToolUse{{ID: rec.use.ID, Name: rec.use.Name, Args: rec.use.Args}},
			Step:    &types.StepApproval{Definition: rec.approval.Definition, Step: rec.approval.Step},
		}
	}
	return types.ToolResult{ID: rec.use.ID, Outcome: types.Succeeded}, nil
}

func toolDef() flowdef.Definition {
	return flowdef.Definition{Name: "tick", Version: "v1", Steps: []flowdef.Step{
		{ID: "call", Kind: flowdef.StepCall, Input: "payload", Call: &flowdef.CallStep{
			Kind:     flowdef.CallTool,
			Name:     "ticker",
			Approval: true,
		}},
	}}
}

func TestDefinitionToolCall(t *testing.T) {
	s := testStack(t)
	tool := &recordingTool{name: "ticker"}
	lang := fakeLang{vals: map[string]flowdef.Value{"payload": "p-1"}}
	comp := Compiler(OnStack(s), WithExprLang(lang))
	cd, err := comp(s, toolDef())
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	for run := range 2 {
		if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, _, status, err := rt.Step(ctx, runtime.State{}); err != nil || status != runtime.DoneStatus {
			t.Fatalf("run %d: status = %v, err = %v, want DoneStatus", run, status, err)
		}
	}
	if len(tool.calls) != 2 {
		t.Fatalf("tool calls = %d, want 2", len(tool.calls))
	}
	first, second := tool.calls[0], tool.calls[1]
	if first.use.ID != "flowdef.tick.call" {
		t.Errorf("call id = %q, want flowdef.tick.call", first.use.ID)
	}
	if first.use.Name != "ticker" {
		t.Errorf("call name = %q, want ticker", first.use.Name)
	}
	if first.args != `"p-1"` {
		t.Errorf("call args = %s, want the input expression's JSON", first.args)
	}
	if !first.hasApproval || first.approval.Definition != "tick" || first.approval.Step != "call" || !first.approval.Required {
		t.Errorf("approval = %+v (present %t), want the required step approval", first.approval, first.hasApproval)
	}
	if second.use.ID != first.use.ID {
		t.Errorf("second run call id = %q, want the same %q", second.use.ID, first.use.ID)
	}
}

func TestDefinitionToolSuspend(t *testing.T) {
	s := testStack(t)
	tool := &recordingTool{name: "gate", err: &types.SuspendError{Reason: types.HumanApproval}}
	comp := Compiler(OnStack(s))
	cd, err := comp(s, flowdef.Definition{Name: "gated", Steps: []flowdef.Step{
		{ID: "ask", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "gate"}},
	}})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, _, status, err := rt.Step(ctx, runtime.State{})
	if status != runtime.SuspendedStatus {
		t.Fatalf("status = %v, want SuspendedStatus", status)
	}
	var se *types.SuspendError
	if !errors.As(err, &se) || se.Reason != types.HumanApproval {
		t.Fatalf("err = %v, want the tool's suspend error", err)
	}
}

func TestDefinitionCompilerRuntime(t *testing.T) {
	s := testStack(t)
	comp := Compiler(OnStack(s))
	cd, err := comp(s, flowdef.Definition{Name: "named", Steps: []flowdef.Step{
		{ID: "hold", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Millisecond}},
	}})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	rt := cd.NewRuntime()
	if rt.Name() != "flowdef" {
		t.Errorf("runtime name = %q, want flowdef", rt.Name())
	}
	if rt.Granularity() != runtime.GranularityTurn {
		t.Errorf("granularity = %v, want GranularityTurn", rt.Granularity())
	}
}

func TestDefinitionModelProfileRefused(t *testing.T) {
	s := testStack(t)
	def := flowdef.Definition{Name: "recipe", Steps: []flowdef.Step{
		{ID: "write", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallModel, Name: "absent"}},
	}}
	_, err := Compiler(OnStack(s))(s, def)
	if err == nil || !strings.Contains(err.Error(), `step "write"`) {
		t.Fatalf("err = %v, want the refusal naming the step", err)
	}
}

// ctxErrProgram fails with the context's own error.
type ctxErrProgram struct{}

func (p ctxErrProgram) Eval(ctx context.Context, _ flowdef.Data, _ flowdef.ExprBudget) (flowdef.Value, error) {
	return nil, ctx.Err()
}

func (p ctxErrProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

func TestDefinitionTryPropagatesSuspension(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{"fallback": flowdef.Data{"recovered": true}}}
	def := flowdef.Definition{Name: "guarded", Steps: []flowdef.Step{
		{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
			Body:  []flowdef.Step{{ID: "hold", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}}},
			Catch: []flowdef.Step{{ID: "saved", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "fallback"}}},
		}},
	}}
	cd, err := Compiler(OnStack(s), WithExprLang(lang))(s, def)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	rt := cd.NewRuntime()
	ctx := gohanctx()
	if _, err := rt.Start(ctx, runtime.AgentRun{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, _, status, err := rt.Step(ctx, runtime.State{})
	var se *types.SuspendError
	if status != runtime.SuspendedStatus || !errors.As(err, &se) {
		t.Fatalf("status = %v, err = %v, want the body's suspension through the try", status, err)
	}
}

func TestDefinitionTryPropagatesCancel(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{"fallback": flowdef.Data{"recovered": true}}}
	def := flowdef.Definition{Name: "guarded", Steps: []flowdef.Step{
		{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
			Body:  []flowdef.Step{{ID: "check", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "ctx"}}},
			Catch: []flowdef.Step{{ID: "saved", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "fallback"}}},
		}},
	}}
	f, err := Compile(def, OnStack(s), WithExprLang(lang))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	ctx, cancel := context.WithCancel(gohanctx())
	cancel()
	got, err := f.Invoke(ctx, flowdef.Data{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the context cancellation through the try", err)
	}
	if _, ran := got["recovered"]; ran {
		t.Errorf("catch ran on a cancelled context: data = %v", got)
	}
}

func TestDefinitionWaitResumeMarker(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{"after": flowdef.Data{"done": true}}}
	def := flowdef.Definition{Name: "timer", Steps: []flowdef.Step{
		{ID: "hold", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
		{ID: "wake", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "after"}},
	}}
	cd, err := Compiler(OnStack(s), WithExprLang(lang))(s, def)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, _, status, err := rt.Step(ctx, runtime.State{})
	var se *types.SuspendError
	if status != runtime.SuspendedStatus || !errors.As(err, &se) {
		t.Fatalf("status = %v, err = %v, want the wait suspension", status, err)
	}
	if string(st.Backend) != `{"resume":"hold"}` {
		t.Fatalf("backend = %s, want the wait resume marker", st.Backend)
	}
	if _, err := rt.Start(ctx, runtime.AgentRun{Input: []types.Message{{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "wake"}},
	}}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st2, _, status2, err := rt.Step(ctx, st)
	if err != nil {
		t.Fatalf("resume Step: %v", err)
	}
	if status2 != runtime.DoneStatus {
		t.Fatalf("resume status = %v, want DoneStatus", status2)
	}
	if len(st2.Backend) != 0 {
		t.Errorf("backend after completion = %s, want the marker cleared", st2.Backend)
	}
}

func TestDefinitionSiblingBodyCallIds(t *testing.T) {
	s := testStack(t)
	tool := &recordingTool{name: "ticker"}
	def := flowdef.Definition{Name: "sibs", Steps: []flowdef.Step{
		{ID: "loopa", Kind: flowdef.StepFor, For: &flowdef.ForStep{Max: 1, Body: []flowdef.Step{
			{ID: "tick", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ticker"}},
		}}},
		{ID: "loopb", Kind: flowdef.StepFor, For: &flowdef.ForStep{Max: 1, Body: []flowdef.Step{
			{ID: "tick", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ticker"}},
		}}},
	}}
	cd, err := Compiler(OnStack(s))(s, def)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, _, status, err := rt.Step(ctx, runtime.State{}); err != nil || status != runtime.DoneStatus {
		t.Fatalf("status = %v, err = %v, want DoneStatus", status, err)
	}
	if len(tool.calls) != 2 {
		t.Fatalf("tool calls = %d, want 2", len(tool.calls))
	}
	first, second := tool.calls[0].use.ID, tool.calls[1].use.ID
	if first != "flowdef.sibs.loopa.0.tick" || second != "flowdef.sibs.loopb.0.tick" {
		t.Errorf("call ids %q, %q, want the sibling bodies journaled apart", first, second)
	}
}

func TestDefinitionSequentialApprovals(t *testing.T) {
	s := testStack(t)
	tool := &recordingTool{name: "gate", err: &types.SuspendError{Reason: types.HumanApproval}, approved: map[string]bool{}}
	def := flowdef.Definition{Name: "seq", Steps: []flowdef.Step{
		{ID: "ask1", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "gate", Approval: true}},
		{ID: "ask2", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "gate", Approval: true}},
	}}
	cd, err := Compiler(OnStack(s))(s, def)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, _, status, err := rt.Step(ctx, runtime.State{})
	var se *types.SuspendError
	if status != runtime.SuspendedStatus || !errors.As(err, &se) {
		t.Fatalf("status = %v, err = %v, want the first ask", status, err)
	}
	if len(st.Pending) != 1 || st.Pending[0].ID != "flowdef.seq.ask1" {
		t.Fatalf("pending = %+v, want the first recorded ask", st.Pending)
	}
	tool.approved["flowdef.seq.ask1"] = true
	if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st2, _, status2, err := rt.Step(ctx, st)
	if status2 != runtime.SuspendedStatus || !errors.As(err, new(*types.SuspendError)) {
		t.Fatalf("status = %v, err = %v, want the second ask", status2, err)
	}
	if len(st2.Pending) != 1 || st2.Pending[0].ID != "flowdef.seq.ask2" {
		t.Fatalf("pending = %+v, want the second recorded ask after the first settled", st2.Pending)
	}
}

func TestDefinitionNestedFlowGovernedRun(t *testing.T) {
	s := testStack(t)
	tool := &recordingTool{name: "ticker"}
	childDef := flowdef.Definition{Name: "child", Steps: []flowdef.Step{
		{ID: "read", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ticker"}},
	}}
	parentDef := flowdef.Definition{Name: "parent", Steps: []flowdef.Step{
		{ID: "hand", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "child"}},
	}}
	comp := Compiler(OnStack(s))
	if _, err := comp(s, childDef); err != nil {
		t.Fatalf("compile child: %v", err)
	}
	cd, err := comp(s, parentDef)
	if err != nil {
		t.Fatalf("compile parent: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, _, status, err := rt.Step(ctx, runtime.State{}); err != nil || status != runtime.DoneStatus {
		t.Fatalf("status = %v, err = %v, want DoneStatus", status, err)
	}
	if len(tool.calls) != 1 {
		t.Fatalf("tool calls = %d, want 1 under the parent's run", len(tool.calls))
	}
	if id := tool.calls[0].use.ID; id != "flowdef.child.hand.read" {
		t.Errorf("call id = %q, want the child's caller-prefixed governed id", id)
	}
}

func TestDefinitionForkOrderAndFailures(t *testing.T) {
	t.Run("inputs-in-order", func(t *testing.T) {
		s := testStack(t)
		lang := fakeLang{vals: map[string]flowdef.Value{"items": []any{"a", "b", "c"}}}
		def := flowdef.Definition{Name: "split", Steps: []flowdef.Step{
			{ID: "fan", Kind: flowdef.StepFork, Input: "items", Fork: &flowdef.ForkStep{Parallelism: 2}},
		}}
		f, err := Compile(def, OnStack(s), WithExprLang(lang))
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		got, err := f.Invoke(gohanctx(), flowdef.Data{})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		results, ok := got["fan"].([]any)
		if !ok || len(results) != 3 {
			t.Fatalf("fork results = %v, want three collected child states", got["fan"])
		}
		for i, want := range []string{"a", "b", "c"} {
			m, ok := results[i].(flowdef.Data)
			if !ok || m["fan"] != want {
				t.Errorf("result %d = %v, want the input %q at its position", i, results[i], want)
			}
		}
	})
	t.Run("fail-fast", func(t *testing.T) {
		s := testStack(t)
		lang := fakeLang{vals: map[string]flowdef.Value{"items": []any{"a", "b", "c"}}}
		def := flowdef.Definition{Name: "split", Steps: []flowdef.Step{
			{ID: "fan", Kind: flowdef.StepFork, Input: "items", Fork: &flowdef.ForkStep{Parallelism: 2, Body: []flowdef.Step{
				{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "no"}},
			}}},
		}}
		f, err := Compile(def, OnStack(s), WithExprLang(lang))
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		_, err = f.Invoke(gohanctx(), flowdef.Data{})
		var pe *types.PartialError
		if err == nil || errors.As(err, &pe) || !strings.Contains(err.Error(), `raised: no`) {
			t.Fatalf("err = %v, want the first branch's failure, not a partial result", err)
		}
	})
	t.Run("collect", func(t *testing.T) {
		s := testStack(t)
		lang := fakeLang{vals: map[string]flowdef.Value{"items": []any{"a", "b", "c"}}}
		def := flowdef.Definition{Name: "split", Steps: []flowdef.Step{
			{ID: "fan", Kind: flowdef.StepFork, Input: "items", Fork: &flowdef.ForkStep{Parallelism: 2, OnError: flowdef.Collect, Body: []flowdef.Step{
				{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "no"}},
			}}},
		}}
		f, err := Compile(def, OnStack(s), WithExprLang(lang))
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		_, err = f.Invoke(gohanctx(), flowdef.Data{})
		var pe *types.PartialError
		if !errors.As(err, &pe) || len(pe.Errors) != 3 {
			t.Fatalf("err = %v, want a partial error over three branches", err)
		}
	})
}
