package hedge

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/route"
)

type fakeModel struct {
	name string
	prof types.ModelProfile
	gen  func(ctx context.Context, yield func(types.ModelChunk, error) bool)
}

func (m *fakeModel) Profile() types.ModelProfile {
	if m.prof.Name == "" {
		p := m.prof
		p.Name = m.name
		p.Caps.Streaming = true
		return p
	}
	return m.prof
}

func (m *fakeModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if m.gen != nil {
			m.gen(ctx, yield)
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil)
	}
}

func collect(seq iter.Seq2[types.ModelChunk, error]) ([]types.ModelChunk, error) {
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

// Idle buckets retire one LRU tail entry per spend: finished runs never
// accumulate, the TTL boundary is exact for retirement and for the reset,
// and an expired bucket reset on its own run's return earns one fresh
// token.
func TestBucketTTLSweep(t *testing.T) {
	base := time.Unix(1_760_000_000, 0)
	now := base
	s := &step{
		policy:  HedgePolicy{Budget: 1},
		buckets: map[string]*bucket{},
		now:     func() time.Time { return now },
	}
	ctx1 := types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r1"})
	ctx2 := types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r2"})
	if !s.spend(ctx1) {
		t.Fatal("r1 first spend must fire on a full bucket")
	}
	now = base.Add(2 * bucketTTL)
	if !s.spend(ctx2) {
		t.Fatal("r2 spend must fire on a fresh full bucket")
	}
	if len(s.buckets) != 1 {
		t.Fatalf("buckets = %d, want 1: the idle r1 bucket must have retired", len(s.buckets))
	}
	if _, ok := s.buckets["r2"]; !ok {
		t.Fatal("the active r2 bucket must survive")
	}
	if !s.spend(ctx1) {
		t.Fatal("a retired run gets a fresh full bucket")
	}

	// The retirement boundary is exact: a tail idle exactly bucketTTL
	// survives the next spend, one tick past it retires alone.
	now = base
	s2 := &step{
		policy:  HedgePolicy{Budget: 1},
		buckets: map[string]*bucket{},
		now:     func() time.Time { return now },
	}
	if !s2.spend(runCtx("e1")) {
		t.Fatal("e1 first spend must fire on a full bucket")
	}
	now = base.Add(bucketTTL)
	if !s2.spend(runCtx("e2")) {
		t.Fatal("e2 spend must fire on a fresh full bucket")
	}
	if len(s2.buckets) != 2 {
		t.Fatalf("buckets = %d, want 2: a tail idle exactly bucketTTL must not retire", len(s2.buckets))
	}
	now = now.Add(time.Nanosecond)
	if !s2.spend(runCtx("e3")) {
		t.Fatal("e3 spend must fire on a fresh full bucket")
	}
	if len(s2.buckets) != 2 {
		t.Fatalf("buckets = %d, want 2: exactly one entry must retire and one insert land", len(s2.buckets))
	}
	if _, ok := s2.buckets["e1"]; ok {
		t.Fatal("the expired tail entry must have retired")
	}
	if _, ok := s2.buckets["e2"]; !ok {
		t.Fatal("the fresh neighbour must survive the tail retirement")
	}

	// The reset boundary is exact: a drained bucket idle exactly
	// bucketTTL still refuses, one tick past it resets in place to
	// exactly one fresh token.
	bnow := base
	bnd := &step{
		policy:  HedgePolicy{Budget: 0.05},
		buckets: map[string]*bucket{},
		now:     func() time.Time { return bnow },
	}
	bctx := runCtx("b1")
	if !bnd.spend(bctx) {
		t.Fatal("b1 first spend must fire on a full bucket")
	}
	if bnd.spend(bctx) {
		t.Fatal("b1 immediate re-spend must refuse at a sub-one refill rate")
	}
	bnow = base.Add(bucketTTL)
	if bnd.spend(bctx) {
		t.Fatal("a bucket idle exactly bucketTTL must not reset")
	}
	bnow = bnow.Add(bucketTTL + time.Nanosecond)
	if !bnd.spend(bctx) {
		t.Fatal("a bucket idle past bucketTTL must reset to a full token")
	}
	if bnd.spend(bctx) {
		t.Fatal("the reset earns exactly one fresh token")
	}
}

func hedgeTargets(models ...types.Model) func() []types.Model {
	return func() []types.Model { return models }
}

// dispatchNext routes a pinned attempt to its named endpoint and every
// other call to the primary: the hedge's secondary reaches next the way
// the fallback would serve it, carrying route.WithTarget.
func dispatchNext(primary types.ModelFunc, models ...types.Model) types.ModelFunc {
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

func runCtx(id string) context.Context {
	return types.WithRunInfo(context.Background(), types.RunInfo{RunID: id})
}

func callWith(t *testing.T, mw types.ModelMiddleware, ctx context.Context, req types.ModelRequest, next types.ModelFunc) ([]types.ModelChunk, error) {
	t.Helper()
	return collect(mw(next)(ctx, req))
}

func TestHedgePolicy(t *testing.T) {
	t.Run("zero-policy-is-inert-without-targets", func(t *testing.T) {
		mw := New(HedgePolicy{})
		chunks, err := callWith(t, mw, runCtx("r1"), types.ModelRequest{},
			func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hi"}, nil)
				}
			})
		if err != nil || len(chunks) != 1 {
			t.Fatalf("chunks = %d err = %v, want passthrough", len(chunks), err)
		}
	})
	t.Run("options-compose", func(t *testing.T) {
		_ = New(HedgePolicy{After: time.Second},
			WithLatency(func(string) time.Duration { return time.Second }),
			WithTelemetry(nil),
		)
	})
}

func TestHedgeGates(t *testing.T) {
	t.Run("chains.hedge-disabled", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "primary"}, nil)
		}}
		var secCalls int
		second := &fakeModel{name: "b", gen: func(context.Context, func(types.ModelChunk, error) bool) {
			secCalls++
		}}
		var counts int
		tel := &fakeTel{onCount: func(string) { counts++ }}
		mw := New(HedgePolicy{
			Disabled: true,
			Targets:  hedgeTargets(primary, second),
			After:    10 * time.Millisecond,
			Budget:   1,
		}, WithTelemetry(tel))
		sink := &Sink{}
		chunks, err := callWith(t, mw, WithSink(runCtx("r1"), sink), types.ModelRequest{}, primary.Generate)
		if err != nil || len(chunks) != 1 || chunks[0].Delta != "primary" {
			t.Fatalf("chunks = %v err = %v, want the primary's own response", chunks, err)
		}
		if secCalls != 0 {
			t.Fatalf("secondary calls = %d, want 0: a disabled hedge never fans out", secCalls)
		}
		if counts != 0 {
			t.Fatalf("telemetry counts = %d, want 0: a disabled hedge spends nothing", counts)
		}
		if attempts, _ := sink.Outcome(); attempts != 0 {
			t.Fatalf("sink attempts = %d, want 0: a disabled hedge records no outcome", attempts)
		}
	})
	t.Run("chains.hedge-requires-run-identity", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "primary"}, nil)
		}}
		var secCalls int
		second := &fakeModel{name: "b", gen: func(context.Context, func(types.ModelChunk, error) bool) {
			secCalls++
		}}
		s := &step{
			policy:  HedgePolicy{Targets: hedgeTargets(primary, second), After: 10 * time.Millisecond, Budget: 1},
			buckets: map[string]*bucket{},
			now:     time.Now,
		}
		for _, ctx := range []context.Context{context.Background(), runCtx("")} {
			chunks, err := callWith(t, s.middleware, ctx, types.ModelRequest{}, primary.Generate)
			if err != nil || len(chunks) != 1 || chunks[0].Delta != "primary" {
				t.Fatalf("chunks = %v err = %v, want the primary's own response without run identity", chunks, err)
			}
		}
		if secCalls != 0 {
			t.Fatalf("secondary calls = %d, want 0: no identity, no extra attempt", secCalls)
		}
		if len(s.buckets) != 0 {
			t.Fatalf("buckets = %d, want 0: no identity, no bucket", len(s.buckets))
		}
	})
}

func TestHedgeTimer(t *testing.T) {
	for _, tt := range []struct {
		name             string
		primaryP90, want time.Duration
	}{
		{"primary P90", 2 * time.Second, 2 * time.Second},
		{"primary P90 below floor", 20 * time.Millisecond, DefaultAfterFloor},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := &fakeModel{name: "primary", gen: func(ctx context.Context, _ func(types.ModelChunk, error) bool) {
					<-ctx.Done()
				}}
				backup := &fakeModel{name: "backup"}
				mw := New(HedgePolicy{Targets: hedgeTargets(primary, backup)}, WithLatency(func(endpoint string) time.Duration {
					if endpoint == primary.name {
						return tt.primaryP90
					}
					return 3 * time.Second
				}))
				start := time.Now()
				chunks, err := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, dispatchNext(primary.Generate, backup))
				if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
					t.Fatalf("chunks = %v, err = %v, want the backup's chunk", chunks, err)
				}
				if elapsed := time.Since(start); elapsed != tt.want {
					t.Fatalf("hedge fired after %v, want %v", elapsed, tt.want)
				}
			})
		})
	}
	t.Run("floor-holds-without-source", func(t *testing.T) {
		slow := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			<-ctx.Done()
		}}
		fast := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(slow, fast), After: 30 * time.Millisecond})
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = callWith(t, mw, runCtx("r1"), types.ModelRequest{}, dispatchNext(slow.Generate, slow, fast))
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("hedge never completed")
		}
	})
	t.Run("metadata-only-first-chunk-does-not-stop-timer", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "thinking"}, nil)
			yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &types.Usage{InputTokens: 1}}, nil)
			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "late"}, nil)
			}
		}}
		second := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 30 * time.Millisecond})
		chunks, _ := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
		if len(chunks) == 0 || chunks[0].Delta != "ok" {
			t.Fatalf("winner = %v, want the second attempt's body chunk", chunks)
		}
	})
}

func TestHedgeAttempts(t *testing.T) {
	t.Run("chains.hedge-fires-on-ttft", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "slow"}, nil)
			}
		}}
		second := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 40 * time.Millisecond})
		chunks, _ := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
		if len(chunks) == 0 || chunks[0].Delta != "ok" {
			t.Fatalf("winner = %v, want the second attempt's chunk", chunks)
		}
	})
	t.Run("chains.hedge-never-same-endpoint", func(t *testing.T) {
		only := &fakeModel{name: "a"}
		mw := New(HedgePolicy{Targets: hedgeTargets(only), After: 10 * time.Millisecond})
		start := time.Now()
		chunks, _ := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, only.Generate)
		if len(chunks) != 1 || chunks[0].Delta != "ok" {
			t.Fatalf("chunks = %v, want the single endpoint's own response", chunks)
		}
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Fatalf("inert step took %v", elapsed)
		}
	})
	t.Run("same-name-target-skipped", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			<-ctx.Done()
		}}
		same := &fakeModel{name: "a"}
		other := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, same, other), After: 20 * time.Millisecond})
		chunks, _ := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, same, other))
		if len(chunks) == 0 || chunks[0].Delta != "ok" {
			t.Fatalf("winner = %v, want the differently named target", chunks)
		}
	})
}

func TestHedgeLoser(t *testing.T) {
	t.Run("chains.hedge-loser-cancelled-and-charged", func(t *testing.T) {
		var (
			mu       sync.Mutex
			primDone bool
		)
		primary := &fakeModel{name: "a", prof: types.ModelProfile{
			Name:    "a",
			Caps:    types.Caps{Streaming: true},
			Pricing: types.Pricing{Input: 0.01, Output: 0.02},
		}, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &types.Usage{InputTokens: 10, OutputTokens: 5}}, nil)
			<-ctx.Done()
			mu.Lock()
			primDone = true
			mu.Unlock()
		}}
		second := &fakeModel{name: "b"}
		st := chains.NewLimitsState()
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 20 * time.Millisecond})
		chunks, _ := callWith(t, mw, types.WithRunInfo(chains.WithLimitsState(context.Background(), st), types.RunInfo{RunID: "r1"}), types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
		if len(chunks) == 0 || chunks[0].Delta != "ok" {
			t.Fatalf("winner = %v, want the second attempt", chunks)
		}
		mu.Lock()
		done := primDone
		mu.Unlock()
		if !done {
			t.Fatal("primary attempt's context was never cancelled")
		}
		if got := st.Cost(); got != 10*0.01+5*0.02 {
			t.Fatalf("ledger cost = %v, want the loser's %v only", got, 10*0.01+5*0.02)
		}
	})
}

// The primary reports usage before the timer arms the secondary, so the
// no-winner flush surfaces that usage first and a consumer stop ends the
// call before the secondary's error is ever yielded.
func TestHedgeNoWinnerStop(t *testing.T) {
	t.Run("no-second-yield-after-stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				u1 := types.Usage{InputTokens: 1}
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &u1}, nil)
				time.Sleep(30 * time.Millisecond)
				u2 := types.Usage{InputTokens: 2}
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &u2}, nil)
			}}
			second := &fakeModel{name: "b", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, errors.New("boom"))
			}}
			mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 20 * time.Millisecond})
			sink := &Sink{}
			ctx := WithSink(runCtx("r1"), sink)
			var (
				chunks []types.ModelChunk
				errs   []error
			)
			mw(dispatchNext(primary.Generate, primary, second))(ctx, types.ModelRequest{})(func(c types.ModelChunk, err error) bool {
				chunks = append(chunks, c)
				errs = append(errs, err)
				return false
			})
			if len(chunks) != 1 {
				t.Fatalf("yields = %d (%v), want exactly one before the stop", len(chunks), chunks)
			}
			if chunks[0].Usage == nil || chunks[0].Usage.InputTokens != 1 {
				t.Fatalf("first yield = %v, want the primary's first usage chunk", chunks[0])
			}
			if errs[0] != nil {
				t.Fatalf("first yield err = %v, want nil", errs[0])
			}
			if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "" {
				t.Fatalf("sink = %d/%q, want 2 and an empty winner", attempts, endpoint)
			}
		})
	})
}

func TestHedgeBudget(t *testing.T) {
	t.Run("chains.hedge-budget-cap", func(t *testing.T) {
		slow := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "slow"}, nil)
			}
		}}
		fast := &fakeModel{name: "b"}
		counts := map[string]int64{}
		var mu sync.Mutex
		tel := &fakeTel{onCount: func(name string) {
			mu.Lock()
			counts[name]++
			mu.Unlock()
		}}
		mw := New(HedgePolicy{
			Targets: hedgeTargets(slow, fast),
			After:   10 * time.Millisecond,
			Budget:  0.05,
		}, WithTelemetry(tel))
		info := types.RunInfo{RunID: "r1"}
		ctx := types.WithRunInfo(context.Background(), info)
		fired := 0
		for range 30 {
			chunks, _ := callWith(t, mw, ctx, types.ModelRequest{}, dispatchNext(slow.Generate, slow, fast))
			if len(chunks) > 0 && chunks[0].Delta == "ok" {
				fired++
			}
		}
		if fired != 2 {
			t.Fatalf("hedges fired = %d, want 2 with a 0.05 bucket capped at one token", fired)
		}
		mu.Lock()
		defer mu.Unlock()
		if counts[MetricBudgetExhausted] != 28 {
			t.Fatalf("budget_exhausted = %d, want 28", counts[MetricBudgetExhausted])
		}
	})
	t.Run("zero-tag-rate-never-hedges", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}}
		second := &fakeModel{name: "b"}
		mw := New(HedgePolicy{
			Targets:     hedgeTargets(primary, second),
			After:       10 * time.Millisecond,
			Budget:      1,
			BudgetByTag: func(types.CostTags) float64 { return 0 },
		})
		ctx := types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r2"})
		chunks, _ := callWith(t, mw, ctx, types.ModelRequest{}, primary.Generate)
		if len(chunks) != 0 {
			t.Fatalf("chunks = %d, want none: zero tag rate must never hedge", len(chunks))
		}
	})
	t.Run("separate-runs-have-separate-buckets", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}}
		second := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 10 * time.Millisecond, Budget: 0.05})
		for _, run := range []string{"r1", "r2"} {
			ctx := types.WithRunInfo(context.Background(), types.RunInfo{RunID: run})
			chunks, _ := callWith(t, mw, ctx, types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
			if len(chunks) == 0 {
				t.Fatalf("run %s: first hedge must fire on a full bucket", run)
			}
		}
	})
	t.Run("chains.hedge-zero-tag-refusal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				select {
				case <-ctx.Done():
				case <-time.After(2 * time.Second):
				}
			}}
			second := &fakeModel{name: "b"}
			tel := newRunTel()
			mw := New(HedgePolicy{
				Targets: hedgeTargets(primary, second),
				After:   10 * time.Millisecond,
				Budget:  1,
				BudgetByTag: func(tags types.CostTags) float64 {
					if tags.CostCenter == "no-hedge" {
						return 0
					}
					return 0.05
				},
			}, WithTelemetry(tel))
			off := types.WithRunInfo(context.Background(),
				types.RunInfo{RunID: "rz", CostTags: types.CostTags{CostCenter: "no-hedge"}})
			chunks, _ := callWith(t, mw, off, types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
			if len(chunks) != 0 {
				t.Fatalf("chunks = %d, want none: the zero-rate run must not hedge", len(chunks))
			}
			if got := tel.total("rz", MetricBudgetExhausted); got != 1 {
				t.Fatalf("budget_exhausted for the zero-rate run = %d, want 1", got)
			}
			keep := types.WithRunInfo(context.Background(),
				types.RunInfo{RunID: "rk", CostTags: types.CostTags{CostCenter: "hedge"}})
			chunks, _ = callWith(t, mw, keep, types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
			if len(chunks) == 0 || chunks[0].Delta != "ok" {
				t.Fatalf("chunks = %v, want the hedged second attempt's chunk", chunks)
			}
			if got := tel.total("rk", MetricBudgetExhausted); got != 0 {
				t.Fatalf("budget_exhausted for the rate-bearing run = %d, want 0", got)
			}
			// A zero or negative base Budget falls back to DefaultBudget.
			mw = New(HedgePolicy{
				Targets: hedgeTargets(primary, second),
				After:   10 * time.Millisecond,
				Budget:  -1,
			}, WithTelemetry(tel))
			fired := 0
			for range 25 {
				chunks, _ = callWith(t, mw, keep, types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
				if len(chunks) > 0 && chunks[0].Delta == "ok" {
					fired++
				}
			}
			if fired != 2 {
				t.Fatalf("hedges fired = %d, want 2 with the DefaultBudget refill", fired)
			}
		})
	})
	t.Run("chains.hedge-budget-bookkeeping-bounded", func(t *testing.T) {
		base := time.Unix(1_760_000_000, 0)
		now := base
		clock := func() time.Time { return now }
		spendRun := func(s *step, id string) bool {
			return s.spend(types.WithRunInfo(context.Background(), types.RunInfo{RunID: id}))
		}
		// Entry counts at two bounded loads: 2000 and then 8000 total
		// spends, one spend operation per run, capped at maxBuckets
		// entries after both loads.
		full := &step{policy: HedgePolicy{Budget: 1}, buckets: map[string]*bucket{}, now: clock}
		for i := range 2000 {
			if !spendRun(full, fmt.Sprintf("load1-%04d", i)) {
				t.Fatalf("load1 run %d must spend on a full bucket", i)
			}
		}
		if len(full.buckets) != maxBuckets {
			t.Fatalf("buckets after 2000 runs = %d, want the %d entry cap", len(full.buckets), maxBuckets)
		}
		if _, ok := full.buckets["load1-0000"]; ok {
			t.Fatal("the oldest load1 entry must have evicted")
		}
		for i := range 6000 {
			if !spendRun(full, fmt.Sprintf("load2-%04d", i)) {
				t.Fatalf("load2 run %d must spend on a full bucket", i)
			}
		}
		if len(full.buckets) != maxBuckets {
			t.Fatalf("buckets after 8000 runs = %d, want the %d entry cap", len(full.buckets), maxBuckets)
		}
		// The retained window holds the last 1024 inserts
		// (load2-4976..load2-5999). Re-touch its tail entry, then one more
		// insert must evict the tail's retained neighbour, not the
		// re-touched run.
		if !spendRun(full, "load2-4976") {
			t.Fatal("re-touching the retained tail entry must spend on its refilled bucket")
		}
		if !spendRun(full, "probe") {
			t.Fatal("a fresh run must spend on a full bucket")
		}
		if len(full.buckets) != maxBuckets {
			t.Fatalf("buckets after the probe insert = %d, want the %d entry cap", len(full.buckets), maxBuckets)
		}
		if _, ok := full.buckets["load2-4976"]; !ok {
			t.Fatal("the re-touched entry must survive the probe insert")
		}
		if _, ok := full.buckets["load2-4977"]; ok {
			t.Fatal("the probe insert must evict the re-touched entry's retained neighbour")
		}
		// A run returning after eviction starts from a fresh bucket and
		// the cap holds: its insert retires another tail entry.
		if !spendRun(full, "load1-0000") {
			t.Fatal("a run returning after eviction must spend on a fresh full bucket")
		}
		if len(full.buckets) != maxBuckets {
			t.Fatalf("buckets after the returning run = %d, want the %d entry cap", len(full.buckets), maxBuckets)
		}
		// Expiry work at two retained sizes below the cap, with a rate
		// < 1: one LRU tail entry retires per spend past the TTL — the
		// same exact delta whatever the retained size was — the expired
		// neighbour survives that retirement, and the surviving drained
		// run returns to exactly one fresh token.
		rate := &step{policy: HedgePolicy{Budget: 0.05}, buckets: map[string]*bucket{}, now: clock}
		for i := range 300 {
			if !spendRun(rate, fmt.Sprintf("s-%04d", i)) {
				t.Fatalf("small-load run %d must spend on a full bucket", i)
			}
		}
		if len(rate.buckets) != 300 {
			t.Fatalf("buckets after 300 runs = %d, want 300 below the cap", len(rate.buckets))
		}
		if spendRun(rate, "s-0001") {
			t.Fatal("a drained surviving bucket must refuse at a sub-one refill rate")
		}
		now = base.Add(2 * bucketTTL)
		if !spendRun(rate, "c-0000") {
			t.Fatal("one spend past the TTL must land on a fresh full bucket")
		}
		if len(rate.buckets) != 300 {
			t.Fatalf("buckets after the expired spend at retained size 300 = %d, want 300: one tail entry retired, one inserted", len(rate.buckets))
		}
		if _, ok := rate.buckets["s-0000"]; ok {
			t.Fatal("the expired tail entry must have retired")
		}
		if _, ok := rate.buckets["s-0001"]; !ok {
			t.Fatal("the expired neighbour must survive one incremental retirement")
		}
		if !spendRun(rate, "s-0001") {
			t.Fatal("an expired-but-retained run must return to a fresh full token")
		}
		if spendRun(rate, "s-0001") {
			t.Fatal("the return earns exactly one fresh token")
		}
		for i := range 800 {
			if !spendRun(rate, fmt.Sprintf("t-%04d", i)) {
				t.Fatalf("large-load run %d must spend on a full bucket", i)
			}
		}
		if len(rate.buckets) != 802 {
			t.Fatalf("buckets after 802 live runs = %d, want 802 below the cap", len(rate.buckets))
		}
		if spendRun(rate, "t-0001") {
			t.Fatal("a drained surviving bucket must refuse at a sub-one refill rate")
		}
		now = base.Add(4 * bucketTTL)
		if !spendRun(rate, "c-0001") {
			t.Fatal("one spend past the TTL must land on a fresh full bucket again")
		}
		if len(rate.buckets) != 802 {
			t.Fatalf("buckets after the expired spend at retained size 802 = %d, want 802: the same single-retirement delta as at size 300", len(rate.buckets))
		}
		if _, ok := rate.buckets["c-0000"]; ok {
			t.Fatal("the expired tail entry must have retired at the larger load too")
		}
		if _, ok := rate.buckets["s-0001"]; !ok {
			t.Fatal("the expired neighbour must survive one incremental retirement at the larger load too")
		}
		if !spendRun(rate, "t-0001") {
			t.Fatal("an expired-but-retained run must return to a fresh full token at the larger load too")
		}
		if spendRun(rate, "t-0001") {
			t.Fatal("the return earns exactly one fresh token")
		}
	})
}

func TestHedgeProviderTools(t *testing.T) {
	t.Run("chains.hedge-refused-with-provider-tools", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "primary"}, nil)
		}}
		second := &fakeModel{name: "b"}
		counts := map[string]int64{}
		var mu sync.Mutex
		tel := &fakeTel{onCount: func(name string) {
			mu.Lock()
			counts[name]++
			mu.Unlock()
		}}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 10 * time.Millisecond}, WithTelemetry(tel))
		req := types.ModelRequest{Tools: []types.ToolSpec{{Name: "search", Executor: types.ByProvider}}}
		chunks, _ := callWith(t, mw, runCtx("r1"), req, primary.Generate)
		if len(chunks) != 1 || chunks[0].Delta != "primary" {
			t.Fatalf("chunks = %v, want the primary's response unchanged", chunks)
		}
		mu.Lock()
		defer mu.Unlock()
		if counts[MetricRefused] != 1 {
			t.Fatalf("refused count = %d, want 1", counts[MetricRefused])
		}
	})
}

func TestHedgeIneligible(t *testing.T) {
	cases := []struct {
		name  string
		prof  types.ModelProfile
		short string
	}{
		{"no-streaming", types.ModelProfile{Name: "a", Caps: types.Caps{Streaming: false}}, "no_streaming"},
		{"batch", types.ModelProfile{Name: "a", Caps: types.Caps{Streaming: true}, LatencyClass: types.Batch}, "batch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			primary := &fakeModel{name: "a", prof: tc.prof}
			second := &fakeModel{name: "b"}
			var refused int64
			tel := &fakeTel{onCount: func(string) { refused++ }}
			mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 10 * time.Millisecond}, WithTelemetry(tel))
			chunks, _ := callWith(t, mw, runCtx("r1"), types.ModelRequest{}, primary.Generate)
			if len(chunks) != 1 {
				t.Fatalf("chunks = %d, want the primary alone", len(chunks))
			}
			if refused != 1 {
				t.Fatalf("refusals = %d, want 1 for %s", refused, tc.short)
			}
		})
	}
}

func TestSink(t *testing.T) {
	t.Run("records-attempts-and-winner", func(t *testing.T) {
		primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
			<-ctx.Done()
		}}
		second := &fakeModel{name: "b"}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, second), After: 10 * time.Millisecond})
		sink := &Sink{}
		ctx := WithSink(runCtx("r1"), sink)
		_, _ = callWith(t, mw, ctx, types.ModelRequest{}, dispatchNext(primary.Generate, primary, second))
		attempts, endpoint := sink.Outcome()
		if attempts != 2 || endpoint != "b" {
			t.Fatalf("attempts = %d endpoint = %q, want 2 and b", attempts, endpoint)
		}
	})
	t.Run("unfired-reports-single-attempt", func(t *testing.T) {
		only := &fakeModel{name: "a"}
		mw := New(HedgePolicy{Targets: hedgeTargets(only), After: time.Hour})
		sink := &Sink{}
		_, _ = callWith(t, mw, WithSink(runCtx("r1"), sink), types.ModelRequest{}, only.Generate)
		if attempts, _ := sink.Outcome(); attempts != 1 {
			t.Fatalf("attempts = %d, want 1", attempts)
		}
	})
}

type fakeTel struct {
	onCount func(name string)
}

func (f *fakeTel) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (f *fakeTel) Count(_ context.Context, name string, _ int64, _ ...types.Attr) {
	if f.onCount != nil {
		f.onCount(name)
	}
}

func (f *fakeTel) Record(context.Context, string, float64, ...types.Attr) {}

// runTel attributes each counter increment to the run identity the
// context carries, so refusals can be checked per run.
type runTel struct {
	fakeTel
	mu    sync.Mutex
	byRun map[string]map[string]int64
}

func newRunTel() *runTel {
	return &runTel{byRun: map[string]map[string]int64{}}
}

func (f *runTel) Count(ctx context.Context, name string, _ int64, _ ...types.Attr) {
	info, _ := types.RunInfoFrom(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	run := f.byRun[info.RunID]
	if run == nil {
		run = map[string]int64{}
		f.byRun[info.RunID] = run
	}
	run[name]++
}

func (f *runTel) total(runID, name string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byRun[runID][name]
}
