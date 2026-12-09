package flow

import (
	"context"
	"iter"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

// waveBarrier counts fan-out children and holds each one until `at`
// children run at once or the guard elapses, so a test observes the real
// peak instead of guessing at scheduling.
type waveBarrier struct {
	counter fanCounter
	release chan struct{}
	once    sync.Once
	at      int
}

func newWaveBarrier(at int) *waveBarrier {
	return &waveBarrier{release: make(chan struct{}), at: at}
}

func (b *waveBarrier) child(_ context.Context, in string) (string, error) {
	b.counter.enter()
	defer b.counter.exit()
	if b.counter.peak() >= b.at {
		b.once.Do(func() { close(b.release) })
	}
	select {
	case <-b.release:
	case <-time.After(2 * time.Second):
	}
	return in, nil
}

// settleProbe records the ledger totals outside each limit-step
// invocation, so a repair step's own settlement is observable apart from
// the final total.
type settleProbe struct {
	mu     sync.Mutex
	costs  []float64
	tokens []int64
}

func (p *settleProbe) middleware(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			for chunk, err := range next(ctx, req) {
				if !yield(chunk, err) {
					return
				}
			}
			st, ok := chains.LimitsStateFrom(ctx)
			if !ok {
				return
			}
			p.mu.Lock()
			p.costs = append(p.costs, st.Cost())
			p.tokens = append(p.tokens, st.Tokens())
			p.mu.Unlock()
		}
	}
}

func TestRecipeRunLimitsScenarios(t *testing.T) {
	t.Run("limits.token-budget-recipe-settlement", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.001, Output: 0.001}
		bounds := types.RunLimits{
			MaxTurns:            10,
			MaxToolCalls:        10,
			MaxCost:             1,
			MaxTotalTokens:      1000,
			MaxWallClock:        time.Minute,
			SoftRatio:           0.8,
			MaxDepth:            2,
			MaxParallelChildren: 4,
			MaxParallelTools:    4,
		}
		first := types.Usage{InputTokens: 100, OutputTokens: 20}
		second := types.Usage{InputTokens: 120, OutputTokens: 10}
		newModel := func() *scriptedModel {
			m := &scriptedModel{profile: types.ModelProfile{Name: "cheap", Caps: types.Caps{Constrained: true}}}
			m.streams = [][]streamItem{
				{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "not a document", Usage: &first}}},
				{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `{"total": 12}`, Usage: &second}}},
			}
			return m
		}
		probe := &settleProbe{}
		build := func(m *scriptedModel, withLimits bool) (*gohan.Stack, error) {
			opts := []gohan.Option{
				gohan.WithModels(m),
				gohan.WithLimitBaseline(bounds),
				gohan.WithPrompts(chains.PromptSet{RepairInstruction: "repair the answer"}),
			}
			if withLimits {
				// The probe registers first, so it sits outside the limit
				// step and reads the ledger after each step's settlement.
				opts = append(opts, gohan.WithModelMiddleware(probe.middleware),
					gohan.WithModelMiddleware(limit.Limits(bounds, pricing)))
			}
			return testBuild(opts...)
		}
		m := newModel()
		s, err := build(m, true)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st)
		got, err := Extract[invoice](s, "cheap").Invoke(ctx, []types.Block{types.Text{Text: "invoice for June"}})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 12 {
			t.Fatalf("result = %+v, want total 12", got)
		}
		if m.calls != 2 {
			t.Fatalf("provider calls = %d, want the repair's two", m.calls)
		}
		probe.mu.Lock()
		stepCosts := append([]float64(nil), probe.costs...)
		stepTokens := append([]int64(nil), probe.tokens...)
		probe.mu.Unlock()
		if len(stepCosts) != 2 || math.Abs(stepCosts[0]-0.12) > 1e-9 || math.Abs(stepCosts[1]-0.25) > 1e-9 {
			t.Fatalf("per-step settled costs = %v, want 0.12 then 0.25 outside each limit step", stepCosts)
		}
		if len(stepTokens) != 2 || stepTokens[0] != 120 || stepTokens[1] != 250 {
			t.Fatalf("per-step settled tokens = %v, want 120 then 250", stepTokens)
		}
		if spent := st.Cost(); math.Abs(spent-0.25) > 1e-9 {
			t.Fatalf("cost = %v, want 0.25", spent)
		}
		if tokens := st.Tokens(); tokens != 250 {
			t.Fatalf("tokens = %d, want 250", tokens)
		}
		bareStack, err := build(newModel(), false)
		if err != nil {
			t.Fatalf("bare build: %v", err)
		}
		bare := chains.NewLimitsState()
		bareCtx := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), bare)
		if _, err := Extract[invoice](bareStack, "cheap").Invoke(bareCtx, []types.Block{types.Text{Text: "invoice for June"}}); err != nil {
			t.Fatalf("bare invoke: %v", err)
		}
		if bare.Cost() != 0 || bare.Tokens() != 0 {
			t.Fatalf("bare ledger cost %v tokens %d, want no charge without the limit step", bare.Cost(), bare.Tokens())
		}
	})
}

func TestSubflowFanCap(t *testing.T) {
	t.Run("subflows.overlapping-wave-tree-cap", func(t *testing.T) {
		ctx := chains.WithRunLimits(t.Context(), types.RunLimits{MaxParallelChildren: 4})
		bar := newWaveBarrier(4)
		child := fanFlow[string, string]{fn: bar.child}
		mr := MapReduce(child, func(mids []string) (string, error) {
			return strings.Join(mids, "|"), nil
		})
		r1 := invokeAsync(t, mr, ctx, []string{"a", "b", "c", "d"})
		r2 := invokeAsync(t, mr, ctx, []string{"e", "f", "g", "h"})
		for i, r := range []fanResult[string]{<-r1, <-r2} {
			if r.err != nil {
				t.Fatalf("wave %d: %v", i+1, r.err)
			}
		}
		if peak := bar.counter.peak(); peak != 4 {
			t.Fatalf("peak concurrent children across waves = %d, want the tree cap 4", peak)
		}
	})

	t.Run("subflows.explicit-wave-cap", func(t *testing.T) {
		ctx := chains.WithRunLimits(t.Context(), types.RunLimits{MaxParallelChildren: 4})
		bar := newWaveBarrier(2)
		f := Fork(fanFlow[string, string]{fn: bar.child}, WithParallelism(2))
		res := <-invokeAsync(t, f, ctx, []string{"1", "2", "3", "4", "5", "6"})
		if res.err != nil {
			t.Fatalf("fork invoke: %v", res.err)
		}
		if peak := bar.counter.peak(); peak != 2 {
			t.Fatalf("peak concurrent children = %d, want the explicit cap 2 under a tree cap of 4", peak)
		}
	})

	t.Run("subflows.bare-recipe-cap", func(t *testing.T) {
		bar := newWaveBarrier(8)
		f := Fork(fanFlow[string, string]{fn: bar.child})
		res := <-invokeAsync(t, f, t.Context(), []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"})
		if res.err != nil {
			t.Fatalf("fork invoke: %v", res.err)
		}
		if peak := bar.counter.peak(); peak != 8 {
			t.Fatalf("peak concurrent children = %d, want the bare default 8", peak)
		}
	})
}
