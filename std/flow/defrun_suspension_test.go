package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// resumeMessage delivers one text block the way a resumed run receives it.
func resumeMessage(text string) []types.Message {
	return []types.Message{{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: text}},
	}}
}

func decodeMarker(t *testing.T, raw []byte) resumeMarker {
	t.Helper()
	var m resumeMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode backend %s: %v", raw, err)
	}
	return m
}

func TestDefinitionMultiSuspend(t *testing.T) {
	s := testStack(t)
	lang := fakeLang{vals: map[string]flowdef.Value{"done": flowdef.Data{"done": true}}}
	def := flowdef.Definition{Name: "multi", Steps: []flowdef.Step{
		{ID: "pause", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
		{ID: "hear", Kind: flowdef.StepListen, Listen: &flowdef.ListenStep{Event: "tick", Key: "last"}},
		{ID: "final", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
		{ID: "sleep", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "done"}},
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
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.Scheduled {
		t.Fatalf("first step: status = %v, err = %v, want the wait suspension", status, err)
	}
	if m := decodeMarker(t, st.Backend); m.Resume != "pause" || len(m.Satisfied) != 0 {
		t.Fatalf("first marker = %+v, want the pause suspension", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("wake")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.AwaitingExternal {
		t.Fatalf("second step: status = %v, err = %v, want the listen suspension", status, err)
	}
	m := decodeMarker(t, st.Backend)
	if m.Resume != "hear" || m.Satisfied["pause"] != "wake" {
		t.Fatalf("second marker = %+v, want the pause satisfaction kept", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("event")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.Scheduled {
		t.Fatalf("third step: status = %v, err = %v, want the final wait suspension", status, err)
	}
	m = decodeMarker(t, st.Backend)
	if m.Resume != "final" || m.Satisfied["pause"] != "wake" || m.Satisfied["hear"] != "event" {
		t.Fatalf("third marker = %+v, want both earlier satisfactions kept", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("wake-final")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if err != nil || status != runtime.DoneStatus {
		t.Fatalf("final step: status = %v, err = %v, want DoneStatus", status, err)
	}
	if len(st.Backend) != 0 {
		t.Errorf("backend after completion = %s, want empty", st.Backend)
	}
}

func TestDefinitionNestedListen(t *testing.T) {
	s := testStack(t)
	child := flowdef.Definition{Name: "child", Steps: []flowdef.Step{
		{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
			Body: []flowdef.Step{{ID: "pipeline", Kind: flowdef.StepDo, Do: []flowdef.Step{
				{ID: "hear", Kind: flowdef.StepListen, Listen: &flowdef.ListenStep{Event: "tick", Key: "last"}},
			}}},
			Catch: []flowdef.Step{{ID: "caught", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "caught"}}},
		}},
		{ID: "after", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
	}}
	parent := flowdef.Definition{Name: "parent", Steps: []flowdef.Step{
		{ID: "hand", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "child"}},
	}}
	comp := Compiler(OnStack(s))
	if _, err := comp(s, child); err != nil {
		t.Fatalf("compile child: %v", err)
	}
	cd, err := comp(s, parent)
	if err != nil {
		t.Fatalf("compile parent: %v", err)
	}
	ctx := gohanctx()
	rt := cd.NewRuntime()
	if _, err := rt.Start(ctx, runtime.AgentRun{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, _, status, err := rt.Step(ctx, runtime.State{})
	var se *types.SuspendError
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.AwaitingExternal {
		t.Fatalf("nested listen: status = %v, err = %v, want the listen suspension", status, err)
	}
	const listenPath = "hand.guard.pipeline.hear"
	if m := decodeMarker(t, st.Backend); m.Resume != listenPath {
		t.Fatalf("marker = %+v, want resume %q", m, listenPath)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("event")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.Scheduled {
		t.Fatalf("after listen: status = %v, err = %v, want the child wait suspension", status, err)
	}
	m := decodeMarker(t, st.Backend)
	if m.Resume != "hand.after" || m.Satisfied[listenPath] != "event" {
		t.Fatalf("marker = %+v, want the nested listen satisfaction kept", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("wake")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if err != nil || status != runtime.DoneStatus {
		t.Fatalf("final step: status = %v, err = %v, want DoneStatus", status, err)
	}
	if len(st.Backend) != 0 {
		t.Errorf("backend after completion = %s, want empty", st.Backend)
	}
}

// tryCatchProgram checks a data value while recording that it ran.
type tryCatchProgram struct {
	key, want string
	ret       flowdef.Value
	seen      *bool
}

func (p tryCatchProgram) Eval(_ context.Context, data flowdef.Data, _ flowdef.ExprBudget) (flowdef.Value, error) {
	got, _ := data[p.key].(string)
	if got != p.want {
		return nil, fmt.Errorf("data[%q] = %q, want %q", p.key, got, p.want)
	}
	if p.seen != nil {
		*p.seen = true
	}
	return p.ret, nil
}

func (p tryCatchProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

type tryCatchLang struct {
	bodySeen  *bool
	catchSeen *bool
}

func (tryCatchLang) Name() string { return "trycatch" }

func (tryCatchLang) Capabilities() flowdef.Capability { return flowdef.Deterministic }

func (l tryCatchLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	switch src {
	case "check-body":
		return tryCatchProgram{key: "pause", want: "wake", ret: flowdef.Data{"body": true}, seen: l.bodySeen}, nil
	case "check-catch":
		return tryCatchProgram{key: "pause", want: "event", ret: flowdef.Data{"caught": true}, seen: l.catchSeen}, nil
	case "fallback":
		return fixedProgram{v: flowdef.Data{"recovered": true}}, nil
	}
	return nil, fmt.Errorf("no program for %q", src)
}

func TestDefinitionTryCatchWaits(t *testing.T) {
	s := testStack(t)
	var bodySeen, catchSeen bool
	lang := tryCatchLang{bodySeen: &bodySeen, catchSeen: &catchSeen}
	def := flowdef.Definition{Name: "guarded", Steps: []flowdef.Step{
		{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
			Body: []flowdef.Step{
				{ID: "pause", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
				{ID: "check", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "check-body"}},
				{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "boom"}},
			},
			Catch: []flowdef.Step{
				{ID: "pause", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
				{ID: "verify", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "check-catch"}},
				{ID: "saved", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "fallback"}},
			},
		}},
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
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.Scheduled {
		t.Fatalf("first step: status = %v, err = %v, want the body wait suspension", status, err)
	}
	if m := decodeMarker(t, st.Backend); m.Resume != "guard.pause" || len(m.Satisfied) != 0 {
		t.Fatalf("first marker = %+v, want the body wait suspension", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("wake")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if status != runtime.SuspendedStatus || !errors.As(err, &se) || se.Reason != types.Scheduled {
		t.Fatalf("second step: status = %v, err = %v, want the catch wait suspension", status, err)
	}
	if !bodySeen {
		t.Fatal("body pause did not receive the wake resume value")
	}
	m := decodeMarker(t, st.Backend)
	if m.Resume != "guard.$catch.pause" || m.Satisfied["guard.pause"] != "wake" {
		t.Fatalf("second marker = %+v, want the body result kept and the catch wait scoped", m)
	}
	if _, shared := m.Satisfied["guard.$catch.pause"]; shared {
		t.Fatalf("second marker = %+v, want no catch satisfaction yet", m)
	}

	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("event")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if err != nil || status != runtime.DoneStatus {
		t.Fatalf("final step: status = %v, err = %v, want DoneStatus", status, err)
	}
	if !catchSeen {
		t.Fatal("catch pause did not receive the event resume value")
	}
	if len(st.Backend) != 0 {
		t.Errorf("backend after completion = %s, want empty", st.Backend)
	}
}

// raiseProgram returns its configured error from every evaluation.
type raiseProgram struct{ err error }

func (p raiseProgram) Eval(context.Context, flowdef.Data, flowdef.ExprBudget) (flowdef.Value, error) {
	return nil, p.err
}

func (p raiseProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

// markProgram records that the catch body evaluated.
type markProgram struct {
	hit *bool
	v   flowdef.Value
}

func (p markProgram) Eval(context.Context, flowdef.Data, flowdef.ExprBudget) (flowdef.Value, error) {
	*p.hit = true
	return p.v, nil
}

func (p markProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

// raiseLang compiles fixed errors and values for the try control tests.
type raiseLang struct {
	errs map[string]error
	vals map[string]flowdef.Value
	hit  *bool
}

func (l raiseLang) Name() string { return "raise" }

func (l raiseLang) Capabilities() flowdef.Capability { return flowdef.Deterministic }

func (l raiseLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	if err, ok := l.errs[src]; ok {
		return raiseProgram{err: err}, nil
	}
	v, ok := l.vals[src]
	if !ok {
		return nil, fmt.Errorf("no program for %q", src)
	}
	if l.hit != nil {
		return markProgram{hit: l.hit, v: v}, nil
	}
	return fixedProgram{v: v}, nil
}

func TestDefinitionTryControlErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"guard-blocked", &types.GuardBlockedError{Stage: types.StageInput, Reason: "blocked"}},
		{"limit-exceeded", &types.LimitExceededError{Limit: "max_turns", Value: 3}},
		{"abort", &types.AbortError{Reason: "stop"}},
		{"handoff", &types.HandoffError{Context: types.HandoffContext{Reason: "human"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testStack(t)
			var caught bool
			lang := raiseLang{
				errs: map[string]error{"boom": tc.err},
				vals: map[string]flowdef.Value{"fallback": flowdef.Data{"recovered": true}},
				hit:  &caught,
			}
			def := flowdef.Definition{Name: "guarded", Steps: []flowdef.Step{
				{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
					Body:  []flowdef.Step{{ID: "boom", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "boom"}}},
					Catch: []flowdef.Step{{ID: "saved", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "fallback"}}},
				}},
			}}
			cd, err := Compiler(OnStack(s), WithExprLang(lang))(s, def)
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			ctx := gohanctx()
			rt := cd.NewRuntime()
			if _, err := rt.Start(ctx, runtime.AgentRun{}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			_, _, _, err = rt.Step(ctx, runtime.State{})
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v propagated", err, tc.err)
			}
			if caught {
				t.Errorf("catch ran on a control error")
			}
		})
	}
}

// mutateProgram writes into the shared nested map, exposing a shallow copy
// as a concurrent map write under -race.
type mutateProgram struct{ key string }

func (p mutateProgram) Eval(_ context.Context, data flowdef.Data, _ flowdef.ExprBudget) (flowdef.Value, error) {
	nested, ok := data["nested"].(map[string]any)
	if !ok {
		return nil, errors.New("nested map missing")
	}
	nested[p.key] = true
	return flowdef.Data{"touched": true}, nil
}

func (p mutateProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

type mutateLang struct{}

func (mutateLang) Name() string { return "mutate" }

func (mutateLang) Capabilities() flowdef.Capability { return flowdef.Deterministic }

func (mutateLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	switch src {
	case "items":
		return fixedProgram{v: []any{"a", "b", "c", "d"}}, nil
	case "mutate":
		return mutateProgram{key: "seen"}, nil
	}
	return nil, fmt.Errorf("no program for %q", src)
}

func TestDefinitionForkDeepCopy(t *testing.T) {
	t.Run("fork-deep-copy", func(t *testing.T) {
		s := testStack(t)
		def := flowdef.Definition{Name: "fan", Steps: []flowdef.Step{
			{ID: "race", Kind: flowdef.StepFork, Input: "items", Fork: &flowdef.ForkStep{
				Parallelism: 4,
				Body: []flowdef.Step{{
					ID: "touch", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: "mutate"},
				}},
			}},
		}}
		f, err := Compile(def, OnStack(s), WithExprLang(mutateLang{}))
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		data := flowdef.Data{"nested": map[string]any{"keep": "v"}}
		got, err := f.Invoke(gohanctx(), data)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		results, ok := got["race"].([]any)
		if !ok || len(results) != 4 {
			t.Fatalf("fork results = %v, want four collected child states", got["race"])
		}
		nested, ok := got["nested"].(map[string]any)
		if !ok || nested["keep"] != "v" {
			t.Fatalf("parent nested = %v, want the original map", got["nested"])
		}
		if _, leaked := nested["seen"]; leaked {
			t.Errorf("fork child mutated the parent's nested map")
		}
	})
}

func TestDefinitionSwitchClassifyValidation(t *testing.T) {
	step := func(cl *flowdef.ClassifyStep) flowdef.Definition {
		return flowdef.Definition{Name: "cls", Steps: []flowdef.Step{
			{ID: "pick", Kind: flowdef.StepSwitch, Switch: &flowdef.SwitchStep{
				Classify: cl,
				Cases: []flowdef.Case{{Match: "a", Body: []flowdef.Step{
					{ID: "no", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "x"}},
				}}},
			}},
		}}
	}
	t.Run("classify-empty-labels", func(t *testing.T) {
		s := testStack(t)
		if _, err := Compiler(OnStack(s))(s, step(&flowdef.ClassifyStep{Profile: "absent"})); err == nil {
			t.Fatal("empty classify labels compiled")
		}
	})
	t.Run("classify-unknown-profile", func(t *testing.T) {
		s := testStack(t)
		cl := &flowdef.ClassifyStep{Profile: "absent", Labels: []string{"a", "b"}}
		_, err := Compiler(OnStack(s))(s, step(cl))
		if err == nil || !strings.Contains(err.Error(), "absent") {
			t.Fatalf("err = %v, want the unknown classify profile refused", err)
		}
	})
}
