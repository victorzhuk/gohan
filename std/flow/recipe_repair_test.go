package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRAGRecipeRepair(t *testing.T) {
	t.Run("principal from context reaches run info", func(t *testing.T) {
		principal := types.Principal{Tenant: "t1", Subject: "u1"}
		var seen types.RunInfo
		var sawInfo bool
		retriever, err := gohan.NewTool("docs", "search the docs",
			func(ctx context.Context, _ struct{}) (types.ToolResult, error) {
				seen, sawInfo = types.RunInfoFrom(ctx)
				return types.ToolResult{
					Content: []types.Block{types.Text{Text: "doc body"}},
					Outcome: types.Succeeded,
				}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool: %v", err)
		}
		answer := &captureFlow{}
		f := RAG[struct{}, []types.Block](&gohan.Stack{}, retriever, answer)
		ctx := types.WithPrincipal(context.Background(), principal)
		ctx = types.WithRunInfo(ctx, types.RunInfo{Flow: "rag", RunID: "run-1"})
		restore := withInjectionGuard(types.Decision[guards.GuardVerdict]{
			Value:      guards.GuardVerdict{Action: guards.Pass},
			Confidence: 1,
		})
		defer restore()
		if _, err := f.Invoke(ctx, struct{}{}); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if !sawInfo {
			t.Fatal("tool saw no run info")
		}
		if seen.Principal.Subject != principal.Subject || seen.Principal.Tenant != principal.Tenant ||
			len(seen.Principal.Scopes) != len(principal.Scopes) {
			t.Fatalf("principal = %+v, want %+v", seen.Principal, principal)
		}
		if seen.Flow != "rag" || seen.RunID != "run-1" {
			t.Fatalf("run info = %+v, want flow and run id preserved", seen)
		}
	})

	t.Run("provided blocks do not alias retriever content", func(t *testing.T) {
		var content []types.Block
		retriever, err := gohan.NewTool("docs", "search the docs",
			func(context.Context, struct{}) (types.ToolResult, error) {
				content = make([]types.Block, 1, 4)
				content[0] = types.Text{Text: "doc body"}
				return types.ToolResult{Content: content, Outcome: types.Succeeded}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool: %v", err)
		}
		answer := gohan.FlowFunc("mutate", func(_ context.Context, in []types.Block) ([]types.Block, error) {
			if len(in) > 0 {
				in[0] = types.Text{Text: "mutated"}
			}
			return in, nil
		})
		f := RAG[struct{}, []types.Block](&gohan.Stack{}, retriever, answer)
		restore := withInjectionGuard(types.Decision[guards.GuardVerdict]{
			Value:      guards.GuardVerdict{Action: guards.Pass},
			Confidence: 1,
		})
		defer restore()
		out, err := f.Invoke(types.WithPrincipal(context.Background(), types.Principal{Subject: "tester"}), struct{}{})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(out) != 2 {
			t.Fatalf("answer blocks = %d, want retrieval plus rendered input", len(out))
		}
		first, ok := content[0].(types.Text)
		if !ok || first.Text != "doc body" {
			t.Fatalf("retriever content = %+v, want it unchanged", content)
		}
	})
}

type ragPolicyDecider struct {
	verdict permission.Verdict
}

func (d ragPolicyDecider) Decide(context.Context, *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	return types.Decision[permission.Verdict]{Value: d.verdict, Confidence: 1}, nil
}

const ragPolicyFlow = "rag-policy"

func ragPolicyStack(t *testing.T, retriever types.Tool, decider types.Decider[*permission.ToolInvocation, permission.Verdict], probe func(types.ToolUse)) *gohan.Stack {
	t.Helper()
	var chain chains.ToolChain
	if probe != nil {
		chain = chains.ToolChain{{
			Name: "probe",
			Kind: chains.KindUser,
			Use: func(next chains.ToolFunc) chains.ToolFunc {
				return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
					probe(call)
					return next(ctx, call)
				}
			},
		}}
	}
	s, err := testBuild(
		gohan.WithModels(newTextModel("cheap", "ok")),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request:   gohan.FlowRequest{Name: ragPolicyFlow},
			Profile:   "cheap",
			Tools:     []types.Tool{retriever},
			ToolChain: chain,
			Decider:   decider,
		}),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

func TestRAGBoundPolicy(t *testing.T) {
	pass := types.Decision[guards.GuardVerdict]{
		Value:      guards.GuardVerdict{Action: guards.Pass},
		Confidence: 1,
	}
	ctx := types.WithRunInfo(
		types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}),
		types.RunInfo{Flow: ragPolicyFlow, RunID: "run-1"},
	)

	t.Run("bound retriever runs through the stack chain", func(t *testing.T) {
		var retrieved int
		var chained []string
		registered, err := gohan.NewTool("docs", "search the docs",
			func(context.Context, struct{}) (types.ToolResult, error) {
				retrieved++
				return types.ToolResult{
					Content: []types.Block{types.Text{Text: "clean passage"}},
					Outcome: types.Succeeded,
				}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool: %v", err)
		}
		s := ragPolicyStack(t, registered, ragPolicyDecider{verdict: permission.Allow}, func(call types.ToolUse) {
			chained = append(chained, call.Name)
		})
		answer := &captureFlow{}
		restore := withInjectionGuard(pass)
		defer restore()
		if _, err := RAG[struct{}, []types.Block](s, registered, answer).Invoke(ctx, struct{}{}); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(chained) != 1 || chained[0] != "docs" {
			t.Fatalf("chain steps = %v, want one docs call", chained)
		}
		if retrieved != 1 {
			t.Fatalf("registered retriever calls = %d, want 1", retrieved)
		}
		if len(answer.got) != 1 || len(answer.got[0]) != 2 {
			t.Fatalf("answer inputs = %+v, want one call with retrieval and rendered input", answer.got)
		}
		if text, ok := answer.got[0][0].(types.Text); !ok || text.Text != "clean passage" {
			t.Fatalf("answer block 0 = %v, want the clean passage", answer.got[0][0])
		}
	})

	t.Run("deny verdict blocks retriever and answer", func(t *testing.T) {
		var registeredCalls, callerCalls int
		var chained []string
		registered, err := gohan.NewTool("docs", "search the docs",
			func(context.Context, struct{}) (types.ToolResult, error) {
				registeredCalls++
				return types.ToolResult{
					Content: []types.Block{types.Text{Text: "registered passage"}},
					Outcome: types.Succeeded,
				}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool registered: %v", err)
		}
		caller, err := gohan.NewTool("docs", "caller search",
			func(context.Context, struct{}) (types.ToolResult, error) {
				callerCalls++
				return types.ToolResult{
					Content: []types.Block{types.Text{Text: "caller passage"}},
					Outcome: types.Succeeded,
				}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool caller: %v", err)
		}
		s := ragPolicyStack(t, registered, ragPolicyDecider{verdict: permission.DenyVerdict}, func(call types.ToolUse) {
			chained = append(chained, call.Name)
		})
		answer := &captureFlow{}
		restore := withInjectionGuard(pass)
		defer restore()
		_, err = RAG[struct{}, []types.Block](s, caller, answer).Invoke(ctx, struct{}{})
		if err == nil || !strings.Contains(err.Error(), "denied by policy") {
			t.Fatalf("err = %v, want the configured deny verdict", err)
		}
		if len(chained) != 0 {
			t.Fatalf("chain steps = %v, want none", chained)
		}
		if registeredCalls != 0 || callerCalls != 0 {
			t.Fatalf("retriever calls registered=%d caller=%d, want none", registeredCalls, callerCalls)
		}
		if len(answer.got) != 0 {
			t.Fatalf("answer invoked %d times, want none", len(answer.got))
		}
	})
}

type repairWaveBarrier struct {
	cur     atomic.Int32
	peak    atomic.Int32
	release chan struct{}
	once    sync.Once
	at      int
}

func (b *repairWaveBarrier) child(_ context.Context, in string) (string, error) {
	now := b.cur.Add(1)
	defer b.cur.Add(-1)
	for {
		p := b.peak.Load()
		if now <= p || b.peak.CompareAndSwap(p, now) {
			break
		}
	}
	if int(now) >= b.at {
		b.once.Do(func() { close(b.release) })
	}
	select {
	case <-b.release:
	case <-time.After(2 * time.Second):
	}
	return in, nil
}

func TestForkRecipeRepair(t *testing.T) {
	t.Run("implicit wave uses larger run limit", func(t *testing.T) {
		const limit = 12
		ctx := chains.WithRunLimits(context.Background(), types.RunLimits{MaxParallelChildren: limit})
		barrier := &repairWaveBarrier{release: make(chan struct{}), at: limit}
		child := fanFlow[string, string]{fn: barrier.child}
		inputs := make([]string, 16)
		for i := range inputs {
			inputs[i] = "v" + string(rune('a'+i))
		}
		out, err := Fork(child).Invoke(ctx, inputs)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(out) != len(inputs) {
			t.Fatalf("results = %d, want %d", len(out), len(inputs))
		}
		if peak := barrier.peak.Load(); peak != limit {
			t.Fatalf("peak concurrent children = %d, want %d", peak, limit)
		}
	})

	t.Run("zero gate capacity refuses the wave", func(t *testing.T) {
		ctx := chains.WithTreeGate(context.Background(), &chains.TreeGate{})
		var ran atomic.Int32
		child := fanFlow[string, string]{fn: func(_ context.Context, in string) (string, error) {
			ran.Add(1)
			return in, nil
		}}
		_, err := Fork(child).Invoke(ctx, []string{"a"})
		if err == nil || !strings.Contains(err.Error(), "flow.fork: zero run-tree gate capacity") {
			t.Fatalf("err = %v, want zero gate capacity error", err)
		}
		if ran.Load() != 0 {
			t.Fatalf("child ran %d times, want 0", ran.Load())
		}
	})

	t.Run("fail fast does not launch after cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var ran atomic.Int32
		child := fanFlow[string, string]{fn: func(_ context.Context, in string) (string, error) {
			ran.Add(1)
			return in, nil
		}}
		_, err := Fork(child).Invoke(ctx, []string{"a", "b", "c"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if ran.Load() != 0 {
			t.Fatalf("child ran %d times after cancellation, want 0", ran.Load())
		}
	})

	t.Run("fail fast skips queued launches", func(t *testing.T) {
		boom := errors.New("boom")
		var started atomic.Int32
		child := fanFlow[string, string]{fn: func(_ context.Context, in string) (string, error) {
			if in == "fail" {
				return "", boom
			}
			started.Add(1)
			return in, nil
		}}
		_, err := Fork(child, WithParallelism(1)).Invoke(
			context.Background(), []string{"fail", "q1", "q2", "q3"})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the failing child's error", err)
		}
		if n := started.Load(); n != 0 {
			t.Fatalf("queued children started %d times after fail-fast cancellation, want 0", n)
		}
	})
}

// itemProgram returns the value stored under key in the current data.
type itemProgram struct{ key string }

func (p itemProgram) Eval(_ context.Context, data flowdef.Data, _ flowdef.ExprBudget) (flowdef.Value, error) {
	return data[p.key], nil
}

func (p itemProgram) Cost() flowdef.CostEstimate { return flowdef.CostEstimate{Steps: 1} }

// itemLang feeds the fork branch selector from the fork item.
type itemLang struct{}

func (itemLang) Name() string { return "item" }

func (itemLang) Capabilities() flowdef.Capability { return flowdef.Deterministic }

func (itemLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	switch src {
	case "items":
		return fixedProgram{v: []any{"wait", "fail"}}, nil
	case "item":
		return itemProgram{key: "fan"}, nil
	}
	return nil, fmt.Errorf("no program for %q", src)
}

func TestDefForkCollectSuspension(t *testing.T) {
	s := testStack(t)
	def := flowdef.Definition{Name: "fan", Steps: []flowdef.Step{
		{ID: "fan", Kind: flowdef.StepFork, Input: "items", Fork: &flowdef.ForkStep{
			Parallelism: 2,
			OnError:     flowdef.Collect,
			Body: []flowdef.Step{
				{ID: "route", Kind: flowdef.StepSwitch, Switch: &flowdef.SwitchStep{
					Expr: "item",
					Cases: []flowdef.Case{
						{Match: "wait", Body: []flowdef.Step{
							{ID: "pause", Kind: flowdef.StepWait, Wait: &flowdef.WaitStep{Duration: time.Hour}},
						}},
						{Match: "fail", Body: []flowdef.Step{
							{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "no"}},
						}},
					},
				}},
			},
		}},
	}}
	cd, err := Compiler(OnStack(s), WithExprLang(itemLang{}))(s, def)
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
		t.Fatalf("first step: status = %v, err = %v, want the branch wait suspension", status, err)
	}
	var pe *types.PartialError
	if errors.As(err, &pe) {
		t.Fatalf("first step: err = %v, want the suspension before collected failures", err)
	}
	const waitPath = "fan.0.route.pause"
	if m := decodeMarker(t, st.Backend); m.Resume != waitPath {
		t.Fatalf("marker = %+v, want resume %q", m, waitPath)
	}
	if _, err := rt.Start(ctx, runtime.AgentRun{Input: resumeMessage("event")}); err != nil {
		t.Fatalf("Start resume: %v", err)
	}
	st, _, status, err = rt.Step(ctx, st)
	if status != runtime.Continue || !errors.As(err, &pe) || len(pe.Errors) != 1 {
		t.Fatalf("second step: status = %v, err = %v, want the collected branch failure after resume", status, err)
	}
}

type repairRouteDecider struct {
	value string
}

func (d repairRouteDecider) Decide(context.Context, string) (types.Decision[string], error) {
	return types.Decision[string]{Value: d.value, Confidence: 1}, nil
}

func TestRouteRecipeRepair(t *testing.T) {
	t.Run("routes map is cloned at construction", func(t *testing.T) {
		routes := map[string]gohan.Flow[string, string]{
			"a": gohan.FlowFunc("a", func(context.Context, string) (string, error) { return "a-out", nil }),
		}
		f := Route(&gohan.Stack{}, repairRouteDecider{value: "a"}, routes)
		routes["a"] = gohan.FlowFunc("swapped", func(context.Context, string) (string, error) {
			return "swapped", nil
		})
		delete(routes, "a")
		got, err := f.Invoke(types.WithPrincipal(context.Background(), types.Principal{Subject: "tester"}), "q")
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got != "a-out" {
			t.Fatalf("result = %q, want a-out", got)
		}
	})

	t.Run("nil route takes unknown path", func(t *testing.T) {
		routes := map[string]gohan.Flow[string, string]{"a": nil}
		f := Route(&gohan.Stack{}, repairRouteDecider{value: "a"}, routes)
		_, err := f.Invoke(types.WithPrincipal(context.Background(), types.Principal{Subject: "tester"}), "q")
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("err = %v, want *types.ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Fatalf("class = %v, want ClassPermanent", modelErr.Class)
		}
		if !strings.Contains(err.Error(), `unknown route "a"`) {
			t.Fatalf("err = %v, want it to name the route", err)
		}
	})
}
