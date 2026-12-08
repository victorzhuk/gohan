package hedge_test

import (
	"context"
	"iter"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
)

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
}
