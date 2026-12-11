package openai_test

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

func TestStreamUsageObserver(t *testing.T) {
	t.Run("same frame before consumer stop", func(t *testing.T) {
		raw := sse(`data: {"model":"served","choices":[{"delta":{"content":"partial"}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":3}}}`+"\n\n", sseDone)
		provider := wireProvider(t, &sseTransport{status: 200, raw: raw}, nil)
		var reports []types.Usage
		ctx := openai.WithStreamUsageObserver(t.Context(), func(use types.Usage) {
			reports = append(reports, use)
		})
		for chunk, err := range provider.Generate(ctx, proofRequest("usage estimated")) {
			if err != nil || chunk.Delta != "partial" || chunk.Usage != nil || chunk.Finish != "" {
				t.Fatalf("first chunk = %+v, %v", chunk, err)
			}
			if len(reports) != 1 || reports[0].InputTokens != 7 || reports[0].CachedInputTokens != 3 ||
				reports[0].OutputTokens != 2 || reports[0].ModelVersion != "served" || reports[0].Estimated {
				t.Fatalf("observed usage = %+v", reports)
			}
			break
		}
		if len(reports) != 1 {
			t.Fatalf("expected one report, got %d", len(reports))
		}
	})

	t.Run("cancellation suppresses unread usage", func(t *testing.T) {
		raw := sse(textFrame("partial"), usageFrame(usageTotals), sseDone)
		provider := wireProvider(t, &sseTransport{status: 200, raw: raw}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx = openai.WithStreamUsageObserver(ctx, func(use types.Usage) {
			t.Errorf("unexpected usage after cancellation: %+v", use)
		})
		var terminal int
		for chunk, err := range provider.Generate(ctx, proofRequest("usage estimated")) {
			if chunk.Delta == "partial" && err == nil {
				cancel()
				continue
			}
			if !errors.Is(err, context.Canceled) || chunk.Usage != nil || chunk.Finish != "" {
				t.Fatalf("terminal chunk = %+v, %v", chunk, err)
			}
			terminal++
		}
		if terminal != 1 {
			t.Fatalf("terminal chunks = %d, want 1", terminal)
		}
	})
}
