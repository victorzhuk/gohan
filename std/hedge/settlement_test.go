package hedge_test

import (
	"context"
	"errors"
	"iter"
	"math"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/route"
)

// dispatchTarget routes a pinned hedge attempt to its named endpoint and
// every other call to the primary.
func dispatchTarget(primary types.ModelFunc, models ...types.Model) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		if name, ok := route.TargetFrom(ctx); ok {
			for _, m := range models {
				if m.Profile().Name == name {
					return m.Generate(ctx, req)
				}
			}
		}
		return primary(ctx, req)
	}
}

type stubModel struct {
	prof types.ModelProfile
	gen  func(ctx context.Context, yield func(types.ModelChunk, error) bool)
}

func (m *stubModel) Profile() types.ModelProfile { return m.prof }

func (m *stubModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) { m.gen(ctx, yield) }
}

func streaming(name string, pricing types.Pricing) types.ModelProfile {
	return types.ModelProfile{Name: name, Caps: types.Caps{Streaming: true}, Pricing: pricing}
}

func collectSettled(seq iter.Seq2[types.ModelChunk, error]) ([]types.ModelChunk, error) {
	var (
		out []types.ModelChunk
		err error
	)
	for c, e := range seq {
		if e != nil {
			err = e
			break
		}
		out = append(out, c)
	}
	return out, err
}

// A discarded hedge attempt charges once with its tokens counted, and the
// serving attempt settles once at its own usage.
func TestHedgeLoserTokens(t *testing.T) {
	t.Run("limits.token-budget-hedge-loser", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.01, Output: 0.02}
		loserUsage := types.Usage{InputTokens: 10, OutputTokens: 5}
		winnerUsage := types.Usage{InputTokens: 20, OutputTokens: 5}
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &loserUsage}, nil) {
					return
				}
				<-ctx.Done()
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok", Usage: &winnerUsage}, nil)
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   20 * time.Millisecond,
		})
		limits := types.RunLimits{MaxWallClock: time.Minute, MaxTotalTokens: 30}
		mw := limit.Limits(limits, pricing)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		chunks, err := collectSettled(mw(hedgeMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, types.ModelRequest{}))
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" || over.Value != 40 {
			t.Fatalf("settlement err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 40}", err)
		}
		if len(chunks) != 1 || chunks[0].Delta != "ok" {
			t.Fatalf("chunks = %v, want the standby's chunk", chunks)
		}
		want := chains.UsageCost(loserUsage, pricing) + chains.UsageCost(winnerUsage, pricing)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("cost = %v, want %v", got, want)
		}
		if got := st.Tokens(); got != 40 {
			t.Fatalf("tokens = %d, want 40", got)
		}
		entries := 0
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			entries++
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "again"}, nil)
			}
		}
		_, err = collectSettled(mw(next)(ctx, types.ModelRequest{}))
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" || over.Value != 40 {
			t.Fatalf("next call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 40}", err)
		}
		if entries != 0 {
			t.Fatalf("model entries = %d, want the refusal to precede the next entry", entries)
		}
	})

	// A secondary an inner limit step already settled stays uncharged: the
	// metered mark, not the forwarding outcome, decides who pays.
	t.Run("secondary_metered_by_inner_limit_charges_once", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.01, Output: 0.02}
		loserUsage := types.Usage{InputTokens: 10, OutputTokens: 5}
		winnerUsage := types.Usage{InputTokens: 20, OutputTokens: 5}
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &winnerUsage}, nil) {
					return
				}
				time.Sleep(50 * time.Millisecond)
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil)
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricing),
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &loserUsage}, nil) {
					return
				}
				<-ctx.Done()
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   20 * time.Millisecond,
		})
		innerMW := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		if _, err := collectSettled(hedgeMW(innerMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("err = %v, want a clean stream", err)
		}
		want := chains.UsageCost(winnerUsage, pricing) + chains.UsageCost(loserUsage, pricing)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("cost = %v, want %v; the metered secondary settles once", got, want)
		}
		if got := st.Tokens(); got != 40 {
			t.Fatalf("tokens = %d, want 40", got)
		}
	})

	t.Run("loser_mark_folds_additively", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.01, CachedInput: 0.005, Output: 0.02}
		// Both attempts serve the same marked request, so each settlement
		// folds the same mark once.
		usage := types.Usage{InputTokens: 5, OutputTokens: 10}
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &usage}, nil) {
					return
				}
				<-ctx.Done()
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok", Usage: &usage}, nil)
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   20 * time.Millisecond,
		})
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		st := chains.NewLimitsState()
		req := chains.Mark(types.ModelRequest{}, chains.Outcome{Hit: true, Tokens: 100})
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		if _, err := collectSettled(mw(hedgeMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, req)); err != nil {
			t.Fatalf("err = %v, want a clean stream", err)
		}
		// The raw usage is disjoint from the prefix the mark names: the
		// fold adds the cached category on top of the reported counts,
		// and the mark never moves tokens out of the input count.
		folded := types.Usage{InputTokens: 5, CachedInputTokens: 100, OutputTokens: 10}
		want := 2 * chains.UsageCost(folded, pricing)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("cost = %v, want the folded loser plus the settled winner %v", got, want)
		}
		if got := st.Tokens(); got != 230 {
			t.Fatalf("tokens = %d, want two folded 115 settlements", got)
		}
	})
}

// The documented composition settles the winner once: the limit step
// outside the hedge charges the usage the winning stream reports, and a
// forwarded winner never reaches the hedge's loser charge again.
func TestHedgeWinnerSettledOnce(t *testing.T) {
	pricing := types.Pricing{Input: 0.01, Output: 0.02}
	usage := types.Usage{InputTokens: 10, OutputTokens: 5}
	standby := &stubModel{
		prof: streaming("b", pricing),
		gen: func(ctx context.Context, _ func(types.ModelChunk, error) bool) {
			<-ctx.Done()
		},
	}
	call := func(primary *stubModel) (iter.Seq2[types.ModelChunk, error], *chains.LimitsState) {
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   2 * time.Second,
		})
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		return mw(hedgeMW(primary.Generate))(ctx, types.ModelRequest{}), st
	}
	want := chains.UsageCost(usage, pricing)

	t.Run("usage-on-the-winning-body-item", func(t *testing.T) {
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hi", Usage: &usage}, nil)
			},
		}
		seq, st := call(primary)
		chunks, err := collectSettled(seq)
		if err != nil {
			t.Fatalf("err = %v, want a clean stream", err)
		}
		if len(chunks) != 1 || chunks[0].Delta != "hi" {
			t.Fatalf("chunks = %v, want the primary's body item", chunks)
		}
		if got := st.Cost(); got != want {
			t.Fatalf("ledger cost = %v, want one call's %v", got, want)
		}
	})

	t.Run("usage-on-the-final-chunk", func(t *testing.T) {
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hello"}, nil)
				yield(types.ModelChunk{Kind: types.DeltaText, Usage: &usage}, nil)
			},
		}
		seq, st := call(primary)
		chunks, err := collectSettled(seq)
		if err != nil {
			t.Fatalf("err = %v, want a clean stream", err)
		}
		if len(chunks) != 2 || chunks[0].Delta != "hello" {
			t.Fatalf("chunks = %v, want the body item then the usage item", chunks)
		}
		u := chunks[1].Usage
		if u == nil || u.InputTokens != usage.InputTokens || u.OutputTokens != usage.OutputTokens {
			t.Fatalf("final usage = %v, want %v", u, &usage)
		}
		if got := st.Cost(); got != want {
			t.Fatalf("ledger cost = %v, want one call's %v", got, want)
		}
	})

	// The winner's final usage can arrive during cleanup, after the
	// consumer stopped: the drain completes it, and an unforwarded usage
	// still reaches a meter exactly once.
	t.Run("usage-drained-after-a-consumer-stop-settles-once", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.01, Output: 0.02}
		loserUsage := types.Usage{InputTokens: 10, OutputTokens: 5}
		winnerUsage := types.Usage{InputTokens: 20, OutputTokens: 5}
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &loserUsage}, nil) {
					return
				}
				<-ctx.Done()
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil)
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "tail", Usage: &winnerUsage}, nil)
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   20 * time.Millisecond,
		})
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		for chunk, err := range mw(hedgeMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("err = %v, want a clean stream", err)
			}
			if chunk.Delta == "ok" {
				break
			}
		}
		want := chains.UsageCost(loserUsage, pricing) + chains.UsageCost(winnerUsage, pricing)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("cost = %v, want %v; the drained winner usage settles once with the loser", got, want)
		}
		if got := st.Tokens(); got != 40 {
			t.Fatalf("tokens = %d, want 40", got)
		}
	})
}

// A winner that fails after its body chunks keeps the usage its error
// item reports: a later cumulative report overwrites an earlier
// forwarded update, so the winner settles once at the served endpoint's
// pricing, and a selected no-winner secondary error settles at its own
// endpoint's pricing.
func TestHedgeTerminalErrorSettlement(t *testing.T) {
	t.Run("usage-on-the-winner-error-item-settles-once", func(t *testing.T) {
		pricing := types.Pricing{Input: 0.01, Output: 0.02}
		earlierUsage := types.Usage{InputTokens: 4, OutputTokens: 2}
		winnerUsage := types.Usage{InputTokens: 10, OutputTokens: 5}
		errFail := errors.New("model failed")
		primary := &stubModel{
			prof: streaming("a", pricing),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hi"}, nil) {
					return
				}
				if !yield(types.ModelChunk{Kind: types.DeltaText, Usage: &earlierUsage}, nil) {
					return
				}
				yield(types.ModelChunk{Kind: types.DeltaText, Usage: &winnerUsage}, errFail)
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricing),
			gen: func(ctx context.Context, _ func(types.ModelChunk, error) bool) {
				<-ctx.Done()
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   2 * time.Second,
		})
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		chunks, err := collectSettled(mw(hedgeMW(primary.Generate))(ctx, types.ModelRequest{}))
		if !errors.Is(err, errFail) {
			t.Fatalf("err = %v, want the winner's failure with its chunk intact", err)
		}
		if len(chunks) != 2 || chunks[0].Delta != "hi" {
			t.Fatalf("chunks = %v, want the body item then the earlier usage update", chunks)
		}
		u := chunks[1].Usage
		if u == nil || u.InputTokens != earlierUsage.InputTokens {
			t.Fatalf("forwarded update = %v, want %v", u, &earlierUsage)
		}
		want := chains.UsageCost(winnerUsage, pricing)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("ledger cost = %v, want the final cumulative usage %v, not the sum of the reports", got, want)
		}
		if got := st.Tokens(); got != 15 {
			t.Fatalf("tokens = %d, want 15", got)
		}
	})

	t.Run("secondary-error-settles-at-its-endpoint", func(t *testing.T) {
		pricingA := types.Pricing{Input: 0.01, Output: 0.02}
		pricingB := types.Pricing{Input: 0.02, Output: 0.04}
		primaryUsage := types.Usage{InputTokens: 7, OutputTokens: 3}
		secondaryUsage := types.Usage{InputTokens: 11, OutputTokens: 2}
		errSecondary := errors.New("secondary failed")
		primary := &stubModel{
			prof: streaming("a", pricingA),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &primaryUsage}, nil) {
					return
				}
				time.Sleep(50 * time.Millisecond)
			},
		}
		standby := &stubModel{
			prof: streaming("b", pricingB),
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &secondaryUsage}, errSecondary)
			},
		}
		hedgeMW := hedge.New(hedge.HedgePolicy{
			Targets: func() []types.Model { return []types.Model{primary, standby} },
			After:   20 * time.Millisecond,
		})
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricingB)
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st)
		_, err := collectSettled(mw(hedgeMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, types.ModelRequest{}))
		if !errors.Is(err, errSecondary) {
			t.Fatalf("err = %v, want the secondary's failure", err)
		}
		want := chains.UsageCost(primaryUsage, pricingA) + chains.UsageCost(secondaryUsage, pricingB)
		if got := st.Cost(); math.Abs(got-want) > 1e-9 {
			t.Fatalf("ledger cost = %v, want the primary at its pricing plus the secondary at its own %v", got, want)
		}
		if got := st.Tokens(); got != 23 {
			t.Fatalf("tokens = %d, want 23", got)
		}
	})
}
