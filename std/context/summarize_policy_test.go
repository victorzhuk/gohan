package context

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	std "github.com/victorzhuk/gohan/std"
)

type m4Policy struct {
	p   SummarizePolicy
	err error
}

func (m m4Policy) SummarizePolicy(context.Context, types.ModelProfile) (SummarizePolicy, error) {
	return m.p, m.err
}

func TestSummarizePolicy(t *testing.T) {
	t.Run("context.summarize-prompt-from-promptset", func(t *testing.T) {
		if std.DefaultPrompts.Compaction == "" {
			t.Fatal("DefaultPrompts carries no compaction instruction")
		}
		if got := chains.PromptFields(std.DefaultPrompts)["Compaction"]; got != std.DefaultPrompts.Compaction {
			t.Fatalf("PromptFields Compaction = %q, want the set's value %q", got, std.DefaultPrompts.Compaction)
		}

		var got SummaryRequest
		var calls int
		call := func(_ context.Context, req SummaryRequest) ([]types.Block, error) {
			calls++
			got = req
			return []types.Block{types.Text{Text: "summary"}}, nil
		}
		s := NewSummarize(WithSummarizeSource(PromptSummaries(std.DefaultPrompts, call)))
		h := compactHistory(textTurn(10))
		if _, err := s.Compact(context.Background(), h, profile(200)); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Fatalf("summary model called %d times, want once", calls)
		}
		if got.Instruction != std.DefaultPrompts.Compaction {
			t.Fatalf("instruction = %q, want the PromptSet compaction prompt", got.Instruction)
		}
		if got.History.Version != h.Version {
			t.Fatalf("history Version = %d, want %d", got.History.Version, h.Version)
		}
		if !reflect.DeepEqual(got.Profile, profile(200)) {
			t.Fatalf("profile = %+v, want the compacted profile", got.Profile)
		}

		if PromptSummaries(std.DefaultPrompts, nil) != nil {
			t.Fatal("nil summary model produced a non-nil source")
		}
		nilSrc := NewSummarize(WithSummarizeSource(PromptSummaries(std.DefaultPrompts, nil)))
		if _, err := nilSrc.Compact(context.Background(), compactHistory(textTurn(10)), profile(200)); err == nil {
			t.Fatal("nil summary model persisted a compaction")
		}
	})

	t.Run("context.summarize-policy-source", func(t *testing.T) {
		t.Run("keep-recent-retained-verbatim", func(t *testing.T) {
			src := &summarizingSource{}
			h := compactHistory(textTurn(10), textTurn(10), textTurn(10))
			s := NewSummarize(WithSummarizeSource(src.summarize),
				WithSummarizePolicySource(m4Policy{p: SummarizePolicy{KeepRecent: 2}}))
			c, err := s.Compact(context.Background(), h, profile(200))
			if err != nil {
				t.Fatal(err)
			}
			if len(src.got.Messages) != 4 {
				t.Fatalf("source received %d messages, want all but the last two", len(src.got.Messages))
			}
			for i, m := range src.got.Messages {
				if m.Role != h.Messages[i].Role || messageText(m) != messageText(h.Messages[i]) {
					t.Fatalf("source message %d differs from the covered prefix", i)
				}
			}
			if c.CoversUpTo != h.Version {
				t.Fatalf("CoversUpTo = %d, want the absolute boundary %d", c.CoversUpTo, h.Version)
			}
			if len(c.Summary) != 6 {
				t.Fatalf("summary holds %d blocks, want four source blocks plus two retained", len(c.Summary))
			}
			for i, msg := range h.Messages[4:] {
				want, ok := msg.Blocks[0].(types.Text)
				got, ok2 := c.Summary[4+i].(types.Text)
				if !ok || !ok2 || got != want {
					t.Fatalf("retained block %d = %v, want the original message block %v verbatim", i, c.Summary[4+i], msg.Blocks[0])
				}
			}
		})

		t.Run("policy-error-fails-closed", func(t *testing.T) {
			want := errors.New("policy boom")
			src := &summarizingSource{}
			s := NewSummarize(WithSummarizeSource(src.summarize),
				WithSummarizePolicySource(m4Policy{err: want}))
			_, err := s.Compact(context.Background(), compactHistory(textTurn(10)), profile(200))
			if !errors.Is(err, want) {
				t.Fatalf("err = %v, want the policy error", err)
			}
			if src.calls != 0 {
				t.Fatalf("summary source called %d times, want none", src.calls)
			}
		})

		t.Run("token-target-checked", func(t *testing.T) {
			out := []types.Block{
				types.Text{Text: "user:" + strings.Repeat("a", 10)},
				types.Text{Text: "assistant:ok " + strings.Repeat("a", 10)},
			}
			wantTokens := textEstimator{}.Estimate(types.ModelRequest{Messages: []types.Message{{Blocks: out}}}, types.Caps{})

			small := NewSummarize(WithSummarizeSource(func(context.Context, stores.History, types.ModelProfile) ([]types.Block, error) {
				return out, nil
			}), WithSummarizePolicySource(m4Policy{p: SummarizePolicy{TargetTokens: 1}}),
				WithSummarizeEstimator(textEstimator{}))
			_, err := small.Compact(context.Background(), compactHistory(textTurn(10)), profile(200))
			if err == nil {
				t.Fatal("oversized summary persisted")
			}
			if !strings.Contains(err.Error(), fmt.Sprint(wantTokens)) || !strings.Contains(err.Error(), "1") {
				t.Fatalf("err = %v, want it to name the estimate %d and the target 1", err, wantTokens)
			}

			large := NewSummarize(WithSummarizeSource(func(context.Context, stores.History, types.ModelProfile) ([]types.Block, error) {
				return out, nil
			}), WithSummarizePolicySource(m4Policy{p: SummarizePolicy{TargetTokens: 100000}}),
				WithSummarizeEstimator(textEstimator{}))
			if _, err := large.Compact(context.Background(), compactHistory(textTurn(10)), profile(200)); err != nil {
				t.Fatalf("target within budget refused: %v", err)
			}

			noEst := NewSummarize(WithSummarizeSource(func(context.Context, stores.History, types.ModelProfile) ([]types.Block, error) {
				return out, nil
			}), WithSummarizePolicySource(m4Policy{p: SummarizePolicy{TargetTokens: 5}}))
			_, err = noEst.Compact(context.Background(), compactHistory(textTurn(10)), profile(200))
			if err == nil || !strings.Contains(err.Error(), "estimator") {
				t.Fatalf("err = %v, want it to require an estimator", err)
			}
		})

		t.Run("nil-policy-source-preserves-behavior", func(t *testing.T) {
			src := &summarizingSource{}
			s := NewSummarize(WithSummarizeSource(src.summarize))
			h := compactHistory(textTurn(10), textTurn(10), textTurn(10))
			if _, err := s.Compact(context.Background(), h, profile(200)); err != nil {
				t.Fatal(err)
			}
			if len(src.got.Messages) != len(h.Messages) {
				t.Fatalf("source received %d messages, want all %d newly covered ones",
					len(src.got.Messages), len(h.Messages))
			}
		})

		t.Run("nil-summary-source-still-refused", func(t *testing.T) {
			s := NewSummarize(WithSummarizePolicySource(m4Policy{p: SummarizePolicy{KeepRecent: 1}}))
			if _, err := s.Compact(context.Background(), compactHistory(textTurn(10)), profile(200)); err == nil {
				t.Fatal("nil summary source persisted a compaction")
			}
		})
	})
}
