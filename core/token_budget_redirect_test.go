package gohan

import (
	"context"
	"iter"
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

func tokenBudgetLimits(tokens int) types.RunLimits {
	return types.RunLimits{
		MaxTurns:            8,
		MaxToolCalls:        50,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            2,
		MaxParallelChildren: 4,
		MaxParallelTools:    4,
		MaxTotalTokens:      tokens,
	}
}

type redirectOldModel struct{ calls atomic.Int64 }

func (m *redirectOldModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:      "native",
		Successor: "new",
		Pricing:   types.Pricing{Input: 1, Output: 1},
	}
}

func (m *redirectOldModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassDeprecated, Provider: "native"})
	}
}

type redirectNewModel struct{ calls atomic.Int64 }

func (m *redirectNewModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "new",
		Pricing: types.Pricing{Input: 0.5, Output: 0.25},
	}
}

func (m *redirectNewModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	usage := types.Usage{InputTokens: 100, OutputTokens: 10}
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "served"}, nil)
		yield(types.ModelChunk{Finish: types.FinishStop, Usage: &usage}, nil)
	}
}

func TestTokenBudgetRedirectScenarios(t *testing.T) {
	t.Run("limits.token-budget-redirect-pricing", func(t *testing.T) {
		old := &redirectOldModel{}
		succ := &redirectNewModel{}
		named := tokenBudgetLimits(150)

		var settledTokens atomic.Int64
		var sawLedger atomic.Bool
		observe := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					st, hasLedger := chains.LimitsStateFrom(ctx)
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
					if hasLedger {
						sawLedger.Store(true)
						settledTokens.Store(st.TreeTokens())
					}
				}
			}
		}
		_, conv := nrrStack(t, old, &bookTool{}, &nrrNoteTool{}, nil, nil,
			WithModelMiddleware(observe, limit.Limits(types.RunLimits{}, types.Pricing{Input: 1, Output: 1})),
			WithModels(succ),
			WithLimits("chat", named),
		)

		var (
			done    types.Done
			doneOK  bool
			sendErr error
		)
		for ev, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
			if err != nil {
				sendErr = err
				break
			}
			if d, ok := ev.(types.Done); ok {
				done, doneOK = d, true
			}
		}
		if sendErr != nil {
			t.Fatalf("send: %v", sendErr)
		}
		if !doneOK || done.Reason != types.StopCompleted {
			t.Fatalf("done = %+v ok=%v, want the completed run", done, doneOK)
		}
		if math.Abs(done.Cost-52.5) > 1e-9 {
			t.Fatalf("done cost = %g, want the successor-priced 52.5", done.Cost)
		}
		if calls := old.calls.Load(); calls != 1 {
			t.Fatalf("old provider calls = %d, want 1", calls)
		}
		if calls := succ.calls.Load(); calls != 1 {
			t.Fatalf("successor provider calls = %d, want 1", calls)
		}
		if !sawLedger.Load() {
			t.Fatal("the run carried no ledger, the settled-token check read nothing")
		}
		if got := settledTokens.Load(); got != 110 {
			t.Fatalf("settled tokens = %d, want exactly the successor's 110", got)
		}
	})
}
