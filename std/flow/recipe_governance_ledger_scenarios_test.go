package flow

import (
	"context"
	"errors"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

func TestRecipeGovernanceLedger(t *testing.T) {
	t.Run("flow.recipe-settlement-once", func(t *testing.T) {
		bounds := governanceBounds(100, 1000, 0.8)
		m := usageModel("cheap",
			usageText("not a document", types.Usage{InputTokens: 100, OutputTokens: 20}),
			usageText(`{"total": 12}`, types.Usage{InputTokens: 120, OutputTokens: 10}),
		)
		probe := &settleProbe{}
		s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
			gohan.WithModelMiddleware(probe.middleware, limit.Limits(bounds, governanceStepPricing)),
		)
		st := chains.NewLimitsState()
		rec := &usageRecorder{}
		ctx := chains.WithUsageRecorder(chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st), rec)
		got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, []types.Block{types.Text{Text: "invoice for June"}})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 12 {
			t.Fatalf("total = %d, want the repaired 12", got.Total)
		}
		if !sameCost(st.Cost(), 70) {
			t.Fatalf("ledger cost = %v, want 70 at the profile pricing", st.Cost())
		}
		if st.Tokens() != 250 {
			t.Fatalf("ledger tokens = %d, want 250", st.Tokens())
		}
		probe.mu.Lock()
		costs := append([]float64(nil), probe.costs...)
		probe.mu.Unlock()
		if len(costs) != 2 || !sameCost(costs[0], 35) || !sameCost(costs[1], 70) {
			t.Fatalf("per-step settled costs = %v, want 35 then 70 outside each limit step", costs)
		}
		recs := rec.snapshot()
		if len(recs) != 2 {
			t.Fatalf("records = %d, want one per settlement", len(recs))
		}
		for i, r := range recs {
			if !sameCost(r.Cost, 35) {
				t.Fatalf("record %d cost = %v, want 35", i, r.Cost)
			}
			if r.Profile != "cheap" {
				t.Fatalf("record %d profile = %q, want cheap", i, r.Profile)
			}
		}
		sum := 0.0
		for _, r := range recs {
			sum += r.Cost
		}
		if !sameCost(st.Cost(), sum) {
			t.Fatalf("ledger cost %v != record sum %v, want them equal", st.Cost(), sum)
		}
	})

	t.Run("flow.recipe-shared-limits", func(t *testing.T) {
		script := func() *scriptedModel {
			return usageModel("cheap",
				usageText("not a document", types.Usage{InputTokens: 100, OutputTokens: 20}),
				usageText(`{"total": 12}`, types.Usage{InputTokens: 120, OutputTokens: 10}),
			)
		}
		in := []types.Block{types.Text{Text: "invoice for June"}}

		t.Run("hard-overrun", func(t *testing.T) {
			bounds := governanceBounds(30, 1000, 0.8)
			m := script()
			s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
				gohan.WithModelMiddleware(limit.Limits(bounds, governanceStepPricing)),
			)
			st := chains.NewLimitsState()
			rec := &usageRecorder{}
			ctx := chains.WithUsageRecorder(chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st), rec)
			if _, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, in); err != nil {
				wantLimitError(t, err, "MaxCost", 35)
			} else {
				t.Fatal("Invoke err = nil, want the cost overrun")
			}
			if m.calls != 1 {
				t.Fatalf("provider calls = %d, want the overrun to stop the repair", m.calls)
			}
			if !sameCost(st.Cost(), 35) {
				t.Fatalf("ledger cost = %v, want 35", st.Cost())
			}
			if len(rec.snapshot()) != 1 {
				t.Fatalf("records = %d, want the one settled call", len(rec.snapshot()))
			}
			rc, err := s.RecipeModelFor("cheap", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			var refused error
			for _, err := range rc.Call(ctx, governanceRequest("invoice for June")) {
				if err != nil {
					refused = err
				}
			}
			wantLimitError(t, refused, "MaxCost", 35)
			if m.calls != 1 {
				t.Fatalf("provider calls = %d, want the refusal before provider entry", m.calls)
			}
		})

		t.Run("bound-edge", func(t *testing.T) {
			bounds := governanceBounds(35, 1000, 0.8)
			m := script()
			s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
				gohan.WithModelMiddleware(limit.Limits(bounds, governanceStepPricing)),
			)
			st := chains.NewLimitsState()
			rec := &usageRecorder{}
			ctx := chains.WithUsageRecorder(chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st), rec)
			if _, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, in); err != nil {
				wantLimitError(t, err, "MaxCost", 70)
			} else {
				t.Fatal("Invoke err = nil, want the cost overrun after the repair settled")
			}
			if m.calls != 2 {
				t.Fatalf("provider calls = %d, want the repair to reach the provider at the bound", m.calls)
			}
		})

		t.Run("soft-ratio", func(t *testing.T) {
			bounds := governanceBounds(100, 1000, 0.5)
			m := usageModel("cheap",
				usageText("not a document", types.Usage{InputTokens: 200, OutputTokens: 20}),
				usageText(`{"total": 12}`, types.Usage{InputTokens: 120, OutputTokens: 10}),
			)
			s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
				gohan.WithModelMiddleware(limit.Limits(bounds, governanceStepPricing)),
			)
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st)
			got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, in)
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("total = %d, want the repaired 12", got.Total)
			}
			warns := st.Warnings()
			if len(warns) != 1 || warns[0].Limit != "MaxCost" {
				t.Fatalf("warnings = %+v, want one MaxCost warning", warns)
			}
		})

		t.Run("inherited-bound-wins", func(t *testing.T) {
			flowBounds := governanceBounds(100, 1000, 0.8)
			inherited := governanceBounds(30, 1000, 0.8)
			m := script()
			s := governanceStack(t, m.profile, flowBounds, nil, []types.Model{m},
				gohan.WithModelMiddleware(limit.Limits(inherited, governanceStepPricing)),
			)
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), inherited), st)
			if _, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, in); err != nil {
				wantLimitError(t, err, "MaxCost", 35)
			} else {
				t.Fatal("Invoke err = nil, want the inherited bound to decide the refusal")
			}
			if m.calls != 1 {
				t.Fatalf("provider calls = %d, want the inherited bound to stop the repair", m.calls)
			}
		})

		t.Run("zero-field-unbounded", func(t *testing.T) {
			flowBounds := governanceBounds(1e9, 150, 0.8)
			inherited := governanceBounds(1e9, 0, 0.8)
			m := usageModel("cheap",
				usageText("not a document", types.Usage{InputTokens: 100, OutputTokens: 50}),
				usageText(`{"total": 12}`, types.Usage{InputTokens: 100}),
			)
			s := governanceStack(t, m.profile, flowBounds, nil, []types.Model{m},
				gohan.WithModelMiddleware(limit.Limits(inherited, governanceStepPricing)),
			)
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), inherited), st)
			got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(ctx, in)
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("total = %d, want the repaired 12 past the flow's token cap", got.Total)
			}
			if m.calls != 2 {
				t.Fatalf("provider calls = %d, want the zero inherited token field to stay unbounded", m.calls)
			}
		})
	})

	t.Run("flow.recipe-standalone-ledger", func(t *testing.T) {
		bounds := governanceBounds(1e9, 150, 0.8)
		m := usageModel("cheap",
			usageText("not a document", types.Usage{InputTokens: 100, OutputTokens: 50}),
			usageText(`{"total": 12}`, types.Usage{InputTokens: 100}),
			usageText(`{"total": 7}`, types.Usage{}),
		)
		entry := &entryProbe{}
		s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
			gohan.WithModelMiddleware(entry.middleware, limit.Limits(bounds, governancePricing)),
		)
		in := []types.Block{types.Text{Text: "invoice for June"}}
		if _, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), in); err != nil {
			wantLimitError(t, err, "MaxTotalTokens", 250)
		} else {
			t.Fatal("first invoke err = nil, want the token overrun")
		}
		if len(entry.ledgers) < 2 {
			t.Fatalf("probe entries = %d, want the attempt and its repair", len(entry.ledgers))
		}
		first := entry.ledgers[0]
		if first == nil || first != entry.ledgers[1] {
			t.Fatal("the attempt and its repair must settle against one invocation ledger")
		}
		if first.TreeTokens() != 250 {
			t.Fatalf("tree tokens = %d, want 250", first.TreeTokens())
		}
		if first.TreeCost() <= 0 {
			t.Fatalf("tree cost = %v, want the settled charges", first.TreeCost())
		}
		got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), in)
		if err != nil {
			t.Fatalf("second invoke: %v", err)
		}
		if got.Total != 7 {
			t.Fatalf("total = %d, want 7 from the fresh ledger's call", got.Total)
		}
		if len(entry.ledgers) != 3 {
			t.Fatalf("probe entries = %d, want two from the first invocation and one from the second", len(entry.ledgers))
		}
		second := entry.ledgers[2]
		if second == nil || second == first {
			t.Fatal("each invocation must seed its own ledger, never one per handle")
		}
	})

	t.Run("flow.recipe-usage-scope", func(t *testing.T) {
		bounds := governanceBounds(1e9, 100000, 0.8)
		m := newGuardedModel(governanceProfile("cheap", types.Caps{Constrained: true}))
		m.script("caller a invoice", 1,
			streamItem{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "not a document",
				Usage: &types.Usage{InputTokens: 100, OutputTokens: 20}}})
		m.script("caller a invoice", 3,
			streamItem{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `{"total": 12}`,
				Usage: &types.Usage{InputTokens: 120, OutputTokens: 10}}})
		m.script("caller b invoice", 1,
			streamItem{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `{"total": 5}`,
				Usage: &types.Usage{InputTokens: 40, OutputTokens: 10}}})
		s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
			gohan.WithModelMiddleware(limit.Limits(bounds, governanceStepPricing)),
		)
		st := chains.NewLimitsState()
		base := chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st)
		recA, recB := &usageRecorder{}, &usageRecorder{}
		errs := make(chan error, 2)
		go func() {
			_, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(chains.WithUsageRecorder(base, recA),
				[]types.Block{types.Text{Text: "caller a invoice"}})
			errs <- err
		}()
		go func() {
			_, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(chains.WithUsageRecorder(base, recB),
				[]types.Block{types.Text{Text: "caller b invoice"}})
			errs <- err
		}()
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent invoke failed: %v", err)
			}
		}
		recsA, recsB := recA.snapshot(), recB.snapshot()
		if len(recsA) != 2 {
			t.Fatalf("caller A records = %d, want its two calls", len(recsA))
		}
		if len(recsB) != 1 {
			t.Fatalf("caller B records = %d, want its one call", len(recsB))
		}
		if recsA[0].Usage.InputTokens != 100 || recsA[0].Usage.OutputTokens != 20 {
			t.Fatalf("caller A first usage = %+v, want {100 20}", recsA[0].Usage)
		}
		if recsA[1].Usage.InputTokens != 120 || recsA[1].Usage.OutputTokens != 10 {
			t.Fatalf("caller A repaired usage = %+v, want {120 10}", recsA[1].Usage)
		}
		if recsB[0].Usage.InputTokens != 40 || recsB[0].Usage.OutputTokens != 10 {
			t.Fatalf("caller B usage = %+v, want {40 10}", recsB[0].Usage)
		}
		sum := recsA[0].Cost + recsA[1].Cost + recsB[0].Cost
		if !sameCost(st.Cost(), sum) {
			t.Fatalf("ledger cost %v != record sum %v, want them equal", st.Cost(), sum)
		}
	})

	t.Run("flow.recipe-recorder-record", func(t *testing.T) {
		bounds := governanceBounds(1e9, 100000, 0.8)
		m := &scriptedModel{profile: governanceProfile("cheap", types.Caps{Constrained: true})}
		m.streams = [][]streamItem{
			{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "a",
				Usage: &types.Usage{InputTokens: 100, OutputTokens: 20, KeyID: "key-cheap"}}}},
			{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "b"}}},
			{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "c",
				Usage: &types.Usage{InputTokens: 50, OutputTokens: 10, Estimated: true}}}},
			{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: "d", Usage: &types.Usage{}}}},
		}
		s := governanceStack(t, m.profile, bounds, nil, []types.Model{m},
			gohan.WithModelMiddleware(limit.Limits(bounds, governanceStepPricing)),
		)
		rc, err := s.RecipeModelFor("cheap", governanceFlow)
		if err != nil {
			t.Fatalf("RecipeModelFor: %v", err)
		}
		st := chains.NewLimitsState()
		rec := &usageRecorder{}
		ctx := chains.WithUsageRecorder(chains.WithLimitsState(chains.WithRunLimits(gohanctx(), bounds), st), rec)
		req := governanceRequest("invoice for June")
		for i := range 4 {
			for _, err := range rc.Call(ctx, req) {
				if err != nil {
					t.Fatalf("call %d: %v", i+1, err)
				}
			}
		}
		recs := rec.snapshot()
		if len(recs) != 4 {
			t.Fatalf("records = %d, want one per settlement, reported or not", len(recs))
		}
		if !recs[0].Reported || recs[0].Usage.InputTokens != 100 || recs[0].Usage.OutputTokens != 20 {
			t.Fatalf("record 0 = %+v, want the reported {100 20} usage", recs[0])
		}
		if !sameCost(recs[0].Cost, 35) {
			t.Fatalf("record 0 cost = %v, want 35", recs[0].Cost)
		}
		if recs[0].Pricing.Input != governancePricing.Input || recs[0].Pricing.Output != governancePricing.Output {
			t.Fatalf("record 0 pricing = %+v, want the profile pricing %+v", recs[0].Pricing, governancePricing)
		}
		if recs[1].Reported || !usageZero(recs[1].Usage) || recs[1].Cost != 0 {
			t.Fatalf("record 1 = %+v, want the unreported settlement", recs[1])
		}
		if !recs[2].Reported || !recs[2].Usage.Estimated {
			t.Fatalf("record 2 = %+v, want the reported estimated usage", recs[2])
		}
		if !sameCost(recs[2].Cost, 17.5) {
			t.Fatalf("record 2 cost = %v, want 17.5", recs[2].Cost)
		}
		if !recs[3].Reported || !usageZero(recs[3].Usage) || !sameCost(recs[3].Cost, 0) {
			t.Fatalf("record 3 = %+v, want the reported empty usage", recs[3])
		}
		for i, r := range recs {
			if r.Usage.KeyID != "" {
				t.Fatalf("record %d usage carries key id %q, want it dropped", i, r.Usage.KeyID)
			}
		}
		want := recs[0].Cost + recs[2].Cost
		if !sameCost(st.Cost(), want) {
			t.Fatalf("ledger cost = %v, want the reported records' sum %v", st.Cost(), want)
		}
	})

	t.Run("flow.recipe-span-lifetime", func(t *testing.T) {
		scan := func(t *testing.T, rec *spanRecorder) {
			t.Helper()
			for _, a := range rec.allAttrs() {
				if a.Key == types.KeyModelKeyID {
					t.Fatalf("attribute %s leaked a credential identity", a.Key)
				}
				if s := attrValueString(a); s != "" &&
					(strings.Contains(s, governanceInstruction) || strings.Contains(s, "invoice for June")) {
					t.Fatalf("attribute %s = %q leaks prompt content", a.Key, s)
				}
			}
		}
		oneSpan := func(t *testing.T, rec *spanRecorder, profile string) *spanRecord {
			t.Helper()
			spans := rec.spansNamed(gohan.SpanChat)
			if len(spans) != 1 {
				t.Fatalf("chat spans = %d, want one per provider attempt", len(spans))
			}
			sp := spans[0]
			if v, ok := attrString(sp.start, types.KeyModelProfile); !ok || v != profile {
				t.Fatalf("start profile attr = %q (ok %v), want %q", v, ok, profile)
			}
			if sp.ends != 1 {
				t.Fatalf("span ends = %d, want exactly one", sp.ends)
			}
			return sp
		}

		t.Run("success", func(t *testing.T) {
			m := &scriptedModel{profile: governanceProfile("cheap", types.Caps{Constrained: true})}
			m.streams = [][]streamItem{usageText(`{"total": 12}`,
				types.Usage{InputTokens: 100, CachedInputTokens: 5, CacheWriteTokens: 3, OutputTokens: 20})}
			rec := &spanRecorder{}
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m},
				gohan.WithTelemetry(rec),
			)
			rc, err := s.RecipeModelFor("cheap", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			for _, err := range rc.Call(gohanctx(), governanceRequest("invoice for June")) {
				if err != nil {
					t.Fatalf("call: %v", err)
				}
			}
			sp := oneSpan(t, rec, "cheap")
			for key, want := range map[string]int64{
				types.KeyUsageInput:       100,
				types.KeyUsageCachedInput: 5,
				types.KeyUsageCacheWrite:  3,
				types.KeyUsageOutput:      20,
			} {
				if v, ok := attrInt(sp.end, key); !ok || v != want {
					t.Fatalf("end attr %s = %d (ok %v), want %d", key, v, ok, want)
				}
			}
			if _, ok := attrString(sp.end, types.KeySuspendReason); ok {
				t.Fatalf("success span ended with a reason: %+v", sp.end)
			}
			scan(t, rec)
		})

		t.Run("rate-limited", func(t *testing.T) {
			m := &scriptedModel{profile: governanceProfile("cheap", types.Caps{Constrained: true})}
			m.streams = [][]streamItem{{{err: &types.ModelError{Class: types.ClassRateLimited, Provider: "cheap", Err: errors.New("rate limited")}}}}
			rec := &spanRecorder{}
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m},
				gohan.WithTelemetry(rec),
			)
			rc, err := s.RecipeModelFor("cheap", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			var got error
			for _, err := range rc.Call(gohanctx(), governanceRequest("invoice for June")) {
				if err != nil {
					got = err
				}
			}
			wantModelError(t, got, types.ClassRateLimited, "cheap")
			sp := oneSpan(t, rec, "cheap")
			if v, ok := attrString(sp.end, types.KeySuspendReason); !ok || v != "rate_limited" {
				t.Fatalf("end reason = %q (ok %v), want rate_limited", v, ok)
			}
			scan(t, rec)
		})

		t.Run("cancel", func(t *testing.T) {
			cm := &cancelModel{profile: governanceProfile("cheap", types.Caps{Constrained: true})}
			rec := &spanRecorder{}
			s := governanceStack(t, cm.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{cm},
				gohan.WithTelemetry(rec),
			)
			rc, err := s.RecipeModelFor("cheap", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			ctx, cancel := context.WithCancel(gohanctx())
			defer cancel()
			chunks := 0
			var got error
			for _, err := range rc.Call(ctx, governanceRequest("invoice for June")) {
				if err != nil {
					got = err
				}
				chunks++
				if chunks == 1 {
					cancel()
				}
			}
			if chunks == 0 {
				t.Fatal("chunks = 0, want the one delta before cancellation")
			}
			if !errors.Is(got, context.Canceled) {
				t.Fatalf("terminal err = %v, want the cancellation surfaced", got)
			}
			sp := oneSpan(t, rec, "cheap")
			if v, ok := attrString(sp.end, types.KeySuspendReason); !ok || v != "cancelled" {
				t.Fatalf("end reason = %q (ok %v), want cancelled", v, ok)
			}
			scan(t, rec)
		})

		t.Run("consumer-stop", func(t *testing.T) {
			m := newTextModel("cheap", "one", "two")
			rec := &spanRecorder{}
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m},
				gohan.WithTelemetry(rec),
			)
			rc, err := s.RecipeModelFor("cheap", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			chunks := 0
			for _, err := range rc.Call(gohanctx(), governanceRequest("invoice for June")) {
				if err != nil {
					t.Fatalf("call: %v", err)
				}
				chunks++
				if chunks == 1 {
					break
				}
			}
			if chunks != 1 {
				t.Fatalf("chunks = %d, want the consumer to stop after one", chunks)
			}
			sp := oneSpan(t, rec, "cheap")
			if v, ok := attrString(sp.end, types.KeySuspendReason); !ok || v != "cancelled" {
				t.Fatalf("end reason = %q (ok %v), want cancelled", v, ok)
			}
			scan(t, rec)
		})

		t.Run("redirect", func(t *testing.T) {
			old := deprecatedModel("old", "new", "key-old")
			newM := newTextModel("new", `{"total": 12}`)
			rec := &spanRecorder{}
			s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{old, newM},
				gohan.WithTelemetry(rec),
			)
			rc, err := s.RecipeModelFor("old", governanceFlow)
			if err != nil {
				t.Fatalf("RecipeModelFor: %v", err)
			}
			for _, err := range rc.Call(gohanctx(), governanceRequest("invoice for June")) {
				if err != nil {
					t.Fatalf("call: %v", err)
				}
			}
			spans := rec.spansNamed(gohan.SpanChat)
			if len(spans) != 2 {
				t.Fatalf("chat spans = %d, want one per attempt across the redirect", len(spans))
			}
			want := []string{"old", "new"}
			for i, sp := range spans {
				if v, ok := attrString(sp.start, types.KeyModelProfile); !ok || v != want[i] {
					t.Fatalf("span %d start profile = %q (ok %v), want %q", i, v, ok, want[i])
				}
				if sp.ends != 1 {
					t.Fatalf("span %d ends = %d, want exactly one", i, sp.ends)
				}
			}
			scan(t, rec)
		})
	})
}
