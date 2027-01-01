package evals

import (
	"context"
	"errors"
	"io"
	"iter"
	"log/slog"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// totalsJudgeModel streams three chunks with running usage totals in one
// call: cumulative tokens, sandbox seconds and provider-tool counters.
type totalsJudgeModel struct {
	calls int
}

func (m *totalsJudgeModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "judge",
		Version: "judge-v1",
		Pricing: types.Pricing{
			Input:         0.001,
			CachedInput:   0.0002,
			CacheWrite:    0.0015,
			Output:        0.002,
			SandboxSecond: 0.01,
			ProviderCall:  map[string]float64{"search": 0.03, "fetch": 0.05},
		},
	}
}

func (m *totalsJudgeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.calls++
		totals := []types.Usage{
			{InputTokens: 10, CacheWriteTokens: 4, OutputTokens: 5},
			{InputTokens: 10, CachedInputTokens: 6, CacheWriteTokens: 4, OutputTokens: 20,
				SandboxSeconds: 1.5, ProviderToolCalls: map[string]int{"search": 1}},
			{InputTokens: 12, CachedInputTokens: 6, CacheWriteTokens: 4, OutputTokens: 20,
				SandboxSeconds: 1.5, ProviderToolCalls: map[string]int{"search": 2, "fetch": 1}},
		}
		deltas := []string{"a", "b", "c"}
		for i, total := range totals {
			if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: deltas[i], Finish: types.FinishStop, Usage: &total}, nil) {
				return
			}
		}
	}
}

// flakyJudgeModel fails its first calls with an error chunk, then answers
// with text and once-at-end usage.
type flakyJudgeModel struct {
	fails int
	delta string
	calls int
}

func (m *flakyJudgeModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "flaky-judge", Version: "flaky-v1"}
}

func (m *flakyJudgeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.calls++
		if m.calls <= m.fails {
			yield(types.ModelChunk{}, errors.New("judge endpoint down"))
			return
		}
		u := types.Usage{InputTokens: 1}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.delta, Finish: types.FinishStop, Usage: &u}, nil)
	}
}

type errorUsageJudgeModel struct {
	usage types.Usage
	delta string
	calls int
}

func (m *errorUsageJudgeModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "error-usage-judge",
		Version: "v1",
		Pricing: types.Pricing{Input: 1, Output: 2},
	}
}

func (m *errorUsageJudgeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.calls++
		if m.calls == 1 {
			u := m.usage
			yield(types.ModelChunk{Usage: &u}, errors.New("judge endpoint failed after charging"))
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.delta, Finish: types.FinishStop}, nil)
	}
}

func TestJudgeLedgerPricing(t *testing.T) {
	t.Run("release.judge-cost-matches-ledger", func(t *testing.T) {
		m := &totalsJudgeModel{}
		o := &Online{}
		job := &evalJob{evalID: "e1"}
		text, err := callJudge(t.Context(), o, job, m, Evidence{}, Rubric{Version: "v1", Instruction: "score"})
		if err != nil {
			t.Fatalf("callJudge: %v", err)
		}
		if text != "abc" {
			t.Fatalf("text = %q, want abc", text)
		}
		final := types.Usage{
			InputTokens:       12,
			CachedInputTokens: 6,
			CacheWriteTokens:  4,
			OutputTokens:      20,
			SandboxSeconds:    1.5,
			ProviderToolCalls: map[string]int{"search": 2, "fetch": 1},
		}
		ledger := chains.NewLimitsState()
		want := ledger.Charge(final, m.Profile().Pricing)
		if math.Abs(job.judgeCost-want) > 1e-9 {
			t.Fatalf("job.judgeCost = %v, want %v", job.judgeCost, want)
		}
		if math.Abs(o.costUsed-want) > 1e-9 {
			t.Fatalf("o.costUsed = %v, want %v", o.costUsed, want)
		}
		if job.judgeTokens != 42 {
			t.Fatalf("job.judgeTokens = %d, want 42", job.judgeTokens)
		}
	})

	t.Run("release.judge-error-usage-charged", func(t *testing.T) {
		m := &errorUsageJudgeModel{usage: types.Usage{InputTokens: 5, OutputTokens: 3}, delta: "0.9"}
		o := &Online{
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			limits: OnlineLimits{MaxRetries: 1},
		}
		job := &evalJob{evalID: "e1"}
		j := Judge{Dimension: "quality", Model: m, Rubric: Rubric{Version: "v1"}}
		text, cat := o.judgeCall(t.Context(), job, j, Evidence{})
		if cat != "" {
			t.Fatalf("category = %q, want none", cat)
		}
		if text != "0.9" {
			t.Fatalf("text = %q, want 0.9", text)
		}
		if m.calls != 2 {
			t.Fatalf("calls = %d, want 2", m.calls)
		}
		const wantTokens = 8
		if job.judgeTokens != wantTokens {
			t.Fatalf("job.judgeTokens = %d, want %d charged from the error chunk", job.judgeTokens, wantTokens)
		}
		if o.tokensUsed != wantTokens {
			t.Fatalf("o.tokensUsed = %d, want %d charged from the error chunk", o.tokensUsed, wantTokens)
		}
		const wantCost = 5*1.0 + 3*2.0
		if math.Abs(job.judgeCost-wantCost) > 1e-9 {
			t.Fatalf("job.judgeCost = %v, want %v", job.judgeCost, wantCost)
		}
		if math.Abs(o.costUsed-wantCost) > 1e-9 {
			t.Fatalf("o.costUsed = %v, want %v", o.costUsed, wantCost)
		}
	})

	t.Run("judge-retry-stays-immediate", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m := &flakyJudgeModel{fails: 1, delta: "ok"}
			o := &Online{
				logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				limits: OnlineLimits{MaxRetries: 1},
			}
			j := Judge{Dimension: "quality", Model: m, Rubric: Rubric{Version: "v1"}}
			start := time.Now()
			text, cat := o.judgeCall(t.Context(), &evalJob{}, j, Evidence{})
			if cat != "" {
				t.Fatalf("category = %q, want none", cat)
			}
			if text != "ok" {
				t.Fatalf("text = %q, want ok", text)
			}
			if m.calls != 2 {
				t.Fatalf("calls = %d, want 2", m.calls)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("fake clock advanced %v, want no advance", elapsed)
			}
		})
	})
}
