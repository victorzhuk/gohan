package hedge_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
)

// usageRecorder collects the settlements the limit and hedge steps report.
type usageRecorder struct {
	mu      sync.Mutex
	records []chains.UsageRecord
}

func (r *usageRecorder) RecordUsage(_ context.Context, rec chains.UsageRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)
}

func (r *usageRecorder) snapshot() []chains.UsageRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]chains.UsageRecord(nil), r.records...)
}

// A loser charged by the hedge step outside the limit step reports its
// settlement to the context's usage recorder too: one record per ledger
// charge, the credential identity dropped, the ledger total the sum of the
// record costs.
func TestHedgeLoserUsageRecorded(t *testing.T) {
	pricing := types.Pricing{Input: 0.01, Output: 0.02}
	loserUsage := types.Usage{InputTokens: 10, OutputTokens: 5, KeyID: "key-a"}
	winnerUsage := types.Usage{InputTokens: 20, OutputTokens: 5, KeyID: "key-b"}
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
	rec := &usageRecorder{}
	ctx := chains.WithUsageRecorder(
		chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"}), st),
		rec,
	)
	chunks, err := collectSettled(mw(hedgeMW(dispatchTarget(primary.Generate, primary, standby)))(ctx, types.ModelRequest{}))
	var over *types.LimitExceededError
	if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" || over.Value != 40 {
		t.Fatalf("settlement err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 40}", err)
	}
	if len(chunks) != 1 || chunks[0].Delta != "ok" {
		t.Fatalf("chunks = %v, want the standby's chunk", chunks)
	}
	records := rec.snapshot()
	if len(records) != 2 {
		t.Fatalf("records = %d (%+v), want one per ledger charge", len(records), records)
	}
	byProfile := make(map[string]chains.UsageRecord, len(records))
	for _, r := range records {
		byProfile[r.Profile] = r
	}
	wantUsage := map[string]types.Usage{"a": loserUsage, "b": winnerUsage}
	for name, want := range wantUsage {
		got, ok := byProfile[name]
		if !ok {
			t.Fatalf("no record for profile %q among %+v", name, records)
		}
		blank := want
		blank.KeyID = ""
		u := got.Usage
		if u.InputTokens != blank.InputTokens ||
			u.CachedInputTokens != blank.CachedInputTokens ||
			u.OutputTokens != blank.OutputTokens ||
			u.CacheWriteTokens != blank.CacheWriteTokens ||
			u.SandboxSeconds != blank.SandboxSeconds ||
			len(u.ProviderToolCalls) != len(blank.ProviderToolCalls) ||
			u.ModelVersion != blank.ModelVersion ||
			u.Estimated != blank.Estimated ||
			u.KeyID != "" {
			t.Fatalf("profile %q usage = %+v, want %+v with KeyID dropped", name, u, blank)
		}
		if wantCost := chains.UsageCost(want, pricing); math.Abs(got.Cost-wantCost) > 1e-9 {
			t.Fatalf("profile %q cost = %v, want %v", name, got.Cost, wantCost)
		}
	}
	if got := st.Cost(); math.Abs(got-(chains.UsageCost(loserUsage, pricing)+chains.UsageCost(winnerUsage, pricing))) > 1e-9 {
		t.Fatalf("ledger cost = %v, want the sum of the record costs", got)
	}
}
