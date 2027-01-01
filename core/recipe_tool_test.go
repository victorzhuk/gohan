package gohan_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

type recipeReadTool struct {
	mu    sync.Mutex
	calls int
}

func (t *recipeReadTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "lookup", Effect: types.ReadOnly}
}

func (t *recipeReadTool) Call(context.Context, json.RawMessage) (types.ToolResult, error) {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	return types.ToolResult{Outcome: types.Succeeded}, nil
}

func (t *recipeReadTool) ran() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

type recipeChainWitness struct {
	mu   sync.Mutex
	seen []types.ToolUse
}

func (w *recipeChainWitness) middleware() types.ToolMiddleware {
	return func(next types.ToolFunc) types.ToolFunc {
		return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			w.mu.Lock()
			w.seen = append(w.seen, call)
			w.mu.Unlock()
			return next(ctx, call)
		}
	}
}

func (w *recipeChainWitness) calls() []types.ToolUse {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]types.ToolUse(nil), w.seen...)
}

func recipeNativeSpec(flow string, dec types.Decider[*permission.ToolInvocation, permission.Verdict], tools []types.Tool, chain chains.ToolChain) gohan.NativeSpec {
	return gohan.NativeSpec{
		Request:   gohan.FlowRequest{Name: flow, Structured: true},
		Profile:   "gov-test",
		Tools:     tools,
		ToolChain: chain,
		Decider:   dec,
	}
}

func recipeBuildStack(t *testing.T, opts ...gohan.Option) *gohan.Stack {
	t.Helper()
	opts = append([]gohan.Option{gohan.WithModels(govModel{})}, opts...)
	st, err := testBuild(opts...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return st
}

func recipeCallArgs() json.RawMessage { return json.RawMessage(`{}`) }

func TestRecipeToolCall(t *testing.T) {
	ctx := context.Background()

	t.Run("policy allow executes tool through chain", func(t *testing.T) {
		tool := &recipeReadTool{}
		witness := &recipeChainWitness{}
		chain := chains.ToolChain{{
			Name: "witness",
			Kind: chains.KindUser,
			Use:  witness.middleware(),
		}}
		st := recipeBuildStack(t, gohan.WithNativeAgent(
			recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, chain),
		))
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		if rt.Spec.Name != "lookup" || rt.Flow != "chat" {
			t.Fatalf("binding = %q flow %q, want lookup chat", rt.Spec.Name, rt.Flow)
		}
		res, err := rt.Call(ctx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if res.Outcome != types.Succeeded {
			t.Fatalf("outcome = %v, want Succeeded", res.Outcome)
		}
		if res.ID == "" {
			t.Fatal("result id is empty")
		}
		if tool.ran() != 1 {
			t.Fatalf("tool calls = %d, want 1", tool.ran())
		}
		seen := witness.calls()
		if len(seen) != 1 || seen[0].Name != "lookup" || seen[0].ID != res.ID {
			t.Fatalf("chain saw %+v, want lookup %q", seen, res.ID)
		}
	})

	t.Run("policy deny refuses without execution", func(t *testing.T) {
		tool := &recipeReadTool{}
		witness := &recipeChainWitness{}
		chain := chains.ToolChain{{
			Name: "witness",
			Kind: chains.KindUser,
			Use:  witness.middleware(),
		}}
		st := recipeBuildStack(t, gohan.WithNativeAgent(
			recipeNativeSpec("chat", govDecider{permission.DenyVerdict}, []types.Tool{tool}, chain),
		))
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		res, err := rt.Call(ctx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if res.Outcome != types.Failed || res.Error == nil || res.Error.Kind != types.Permanent {
			t.Fatalf("result = %+v, want Permanent failure", res)
		}
		if !strings.HasPrefix(res.Error.Message, runtime.NotExecutedPrefix) {
			t.Fatalf("error = %q, want %q prefix", res.Error.Message, runtime.NotExecutedPrefix)
		}
		if tool.ran() != 0 || len(witness.calls()) != 0 {
			t.Fatalf("tool calls = %d chain calls = %d, want 0", tool.ran(), len(witness.calls()))
		}
	})

	t.Run("policy ask suspends without execution", func(t *testing.T) {
		tool := &recipeReadTool{}
		witness := &recipeChainWitness{}
		chain := chains.ToolChain{{
			Name: "witness",
			Kind: chains.KindUser,
			Use:  witness.middleware(),
		}}
		st := recipeBuildStack(t, gohan.WithNativeAgent(
			recipeNativeSpec("chat", govDecider{permission.Ask}, []types.Tool{tool}, chain),
		))
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		_, err = rt.Call(ctx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		var se *types.SuspendError
		if !errors.As(err, &se) {
			t.Fatalf("call err = %v, want Suspension", err)
		}
		if se.Reason != types.HumanApproval {
			t.Fatalf("suspend reason = %q, want %q", se.Reason, types.HumanApproval)
		}
		calls, ok := se.Payload.([]types.ToolUse)
		if !ok || len(calls) != 1 || calls[0].Name != "lookup" || calls[0].ID == "" {
			t.Fatalf("suspend payload = %#v, want one identified lookup call", se.Payload)
		}
		if tool.ran() != 0 || len(witness.calls()) != 0 {
			t.Fatalf("tool calls = %d chain calls = %d, want 0", tool.ran(), len(witness.calls()))
		}
	})

	t.Run("caller supplied id preserved", func(t *testing.T) {
		tool := &recipeReadTool{}
		witness := &recipeChainWitness{}
		chain := chains.ToolChain{{
			Name: "witness",
			Kind: chains.KindUser,
			Use:  witness.middleware(),
		}}
		st := recipeBuildStack(t, gohan.WithNativeAgent(
			recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, chain),
		))
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		res, err := rt.Call(ctx, types.ToolUse{ID: "caller-1", Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if res.ID != "caller-1" {
			t.Fatalf("result id = %q, want caller-1", res.ID)
		}
		seen := witness.calls()
		if len(seen) != 1 || seen[0].ID != "caller-1" {
			t.Fatalf("chain saw %+v, want caller-1", seen)
		}
	})

	t.Run("distinct generated ids", func(t *testing.T) {
		tool := &recipeReadTool{}
		witness := &recipeChainWitness{}
		chain := chains.ToolChain{{
			Name: "witness",
			Kind: chains.KindUser,
			Use:  witness.middleware(),
		}}
		st := recipeBuildStack(t, gohan.WithNativeAgent(
			recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, chain),
		))
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		first, err := rt.Call(ctx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("first call: %v", err)
		}
		second, err := rt.Call(ctx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("second call: %v", err)
		}
		if first.ID == "" || second.ID == "" || first.ID == second.ID {
			t.Fatalf("ids = %q and %q, want two distinct non-empty ids", first.ID, second.ID)
		}
		if tool.ran() != 2 {
			t.Fatalf("tool calls = %d, want 2", tool.ran())
		}
	})

	t.Run("inherited ledger exhaustion refuses next call", func(t *testing.T) {
		tool := &recipeReadTool{}
		st := recipeBuildStack(t,
			gohan.WithLimits("chat", types.RunLimits{MaxToolCalls: 1}),
			gohan.WithNativeAgent(recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, nil)),
		)
		rt, ok, err := st.RecipeToolCall(ctx, "lookup")
		if err != nil || !ok {
			t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
		}
		ledger := chains.NewLimitsState()
		callCtx := chains.WithLimitsState(ctx, ledger)
		if res, err := rt.Call(callCtx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()}); err != nil || res.Outcome != types.Succeeded {
			t.Fatalf("first call = %+v err %v, want Succeeded", res, err)
		}
		res, err := rt.Call(callCtx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
		if err != nil {
			t.Fatalf("second call: %v", err)
		}
		if res.Outcome != types.Failed || res.Error == nil || !strings.HasPrefix(res.Error.Message, runtime.NotExecutedPrefix) {
			t.Fatalf("second result = %+v, want not-executed failure", res)
		}
		if tool.ran() != 1 {
			t.Fatalf("tool calls = %d, want 1", tool.ran())
		}
	})

	t.Run("ambient native bounds are not widened", func(t *testing.T) {
		cases := []struct {
			name       string
			configured int
			ambient    int
		}{
			{name: "ambient stricter than configured", configured: 8, ambient: 1},
			{name: "configured stricter than ambient", configured: 1, ambient: 8},
			{name: "unbounded ambient keeps configured bound", configured: 1, ambient: 0},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tool := &recipeReadTool{}
				st := recipeBuildStack(t,
					gohan.WithLimits("chat", types.RunLimits{MaxToolCalls: tc.configured}),
					gohan.WithNativeAgent(recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, nil)),
				)
				if limits, ok := st.Limits("chat"); !ok || limits.MaxToolCalls != tc.configured {
					t.Fatalf("flow limits = %+v ok %v, want MaxToolCalls %d", limits, ok, tc.configured)
				}
				rt, ok, err := st.RecipeToolCall(ctx, "lookup")
				if err != nil || !ok {
					t.Fatalf("RecipeToolCall = ok %v err %v, want bound", ok, err)
				}
				ledger := chains.NewLimitsState()
				ambient := types.RunLimits{
					MaxTurns: 10, MaxToolCalls: tc.ambient, MaxWallClock: time.Minute, SoftRatio: 0.8,
					MaxDepth: 4, MaxParallelChildren: 2, MaxParallelTools: 2,
				}
				callCtx := chains.WithRunLimits(chains.WithLimitsState(ctx, ledger), ambient)
				if res, err := rt.Call(callCtx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()}); err != nil || res.Outcome != types.Succeeded {
					t.Fatalf("first call = %+v err %v, want Succeeded", res, err)
				}
				res, err := rt.Call(callCtx, types.ToolUse{Name: "lookup", Args: recipeCallArgs()})
				if err != nil {
					t.Fatalf("second call: %v", err)
				}
				if res.Outcome != types.Failed || res.Error == nil || !strings.HasPrefix(res.Error.Message, runtime.NotExecutedPrefix) {
					t.Fatalf("second result = %+v, want not-executed failure under effective bound", res)
				}
				if tool.ran() != 1 {
					t.Fatalf("tool calls = %d, want 1", tool.ran())
				}
			})
		}
	})

	t.Run("ambiguous binding requires active flow", func(t *testing.T) {
		tool := &recipeReadTool{}
		st := recipeBuildStack(t,
			gohan.WithNativeAgent(recipeNativeSpec("alpha", govDecider{permission.Allow}, []types.Tool{tool}, nil)),
			gohan.WithNativeAgent(recipeNativeSpec("beta", govDecider{permission.Allow}, []types.Tool{tool}, nil)),
		)
		if _, ok, err := st.RecipeToolCall(ctx, "lookup"); ok || err == nil {
			t.Fatalf("ambiguous RecipeToolCall = ok %v err %v, want refusal", ok, err)
		} else if !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
			t.Fatalf("ambiguity error = %v, want alpha and beta named", err)
		}
		active := types.WithRunInfo(ctx, types.RunInfo{Flow: "beta"})
		rt, ok, err := st.RecipeToolCall(active, "lookup")
		if err != nil || !ok || rt.Flow != "beta" {
			t.Fatalf("active flow binding = %+v ok %v err %v, want beta", rt, ok, err)
		}
		if res, err := rt.Call(active, types.ToolUse{Name: "lookup", Args: recipeCallArgs()}); err != nil || res.Outcome != types.Succeeded {
			t.Fatalf("active flow call = %+v err %v, want Succeeded", res, err)
		}
		other := types.WithRunInfo(ctx, types.RunInfo{Flow: "alpha"})
		if _, err := rt.Call(other, types.ToolUse{Name: "lookup", Args: recipeCallArgs()}); err == nil {
			t.Fatal("call under a different active flow succeeded, want refusal")
		} else if !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
			t.Fatalf("call-time flow error = %v, want alpha and beta named", err)
		}
		if tool.ran() != 1 {
			t.Fatalf("tool calls = %d, want 1", tool.ran())
		}
	})

	t.Run("non read only binding refused", func(t *testing.T) {
		tool := &govTool{}
		st := recipeBuildStack(t,
			gohan.WithNativeAgent(recipeNativeSpec("chat", govDecider{permission.Allow}, []types.Tool{tool}, nil)),
		)
		if _, ok, err := st.RecipeToolCall(ctx, "confirm"); ok || err == nil {
			t.Fatalf("side-effect RecipeToolCall = ok %v err %v, want refusal", ok, err)
		} else if !strings.Contains(strings.ToLower(err.Error()), "readonly") {
			t.Fatalf("side-effect error = %v, want ReadOnly named", err)
		}
		if tool.ran() != 0 {
			t.Fatalf("side-effect tool calls = %d, want 0", tool.ran())
		}
	})
}
