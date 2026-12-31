package hedge

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// take composes the entry readiness check and the fire-time debit the
// bucket tests treat as one token spend.
func (s *step) take(ctx context.Context) bool {
	return s.ready(ctx) && s.debit(ctx)
}

type repairTel struct {
	mu     sync.Mutex
	counts []repairCount
}

type repairCount struct {
	name  string
	attrs []types.Attr
}

func (r *repairTel) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (r *repairTel) Count(_ context.Context, name string, _ int64, attrs ...types.Attr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts = append(r.counts, repairCount{name: name, attrs: append([]types.Attr(nil), attrs...)})
}

func (r *repairTel) Record(context.Context, string, float64, ...types.Attr) {}

func (r *repairTel) count(name string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.counts {
		if c.name == name {
			n++
		}
	}
	return n
}

func (r *repairTel) last(name string) []types.Attr {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.counts) - 1; i >= 0; i-- {
		if r.counts[i].name == name {
			return r.counts[i].attrs
		}
	}
	return nil
}

func attrString(attrs []types.Attr, key string) string {
	for _, a := range attrs {
		if a.Key == key {
			s, _ := a.Value.(string)
			return s
		}
	}
	return ""
}

func TestHedgeRepairBudget(t *testing.T) {
	t.Run("secondary-start-debits-ready-token", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var calls atomic.Int32
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if calls.Add(1) == 1 {
					yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil)
					return
				}
				select {
				case <-ctx.Done():
				case <-time.After(50 * time.Millisecond):
					yield(types.ModelChunk{Kind: types.DeltaText, Delta: "slow"}, nil)
				}
			}}
			secondary := &fakeModel{name: "b"}
			tel := &repairTel{}
			mw := New(HedgePolicy{
				Targets: hedgeTargets(primary, secondary),
				After:   20 * time.Millisecond,
				Budget:  0.05,
			}, WithTelemetry(tel))
			ctx := runCtx("r-budget")
			chunks, err := callWith(t, mw, ctx, types.ModelRequest{}, dispatchNext(primary.Generate, primary, secondary))
			if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
				t.Fatalf("first call = %v, err = %v, want primary ok", chunks, err)
			}
			if got := tel.count(MetricBudgetExhausted); got != 0 {
				t.Fatalf("budget_exhausted after fast primary = %d, want 0", got)
			}
			chunks, err = callWith(t, mw, ctx, types.ModelRequest{}, dispatchNext(primary.Generate, primary, secondary))
			if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
				t.Fatalf("second call = %v, err = %v, want secondary ok: the fast primary left the token unspent", chunks, err)
			}
			if got := tel.count(MetricFired); got != 1 {
				t.Fatalf("hedge fired = %d, want 1", got)
			}
		})
	})
}

func TestHedgeRepairCleanPrimary(t *testing.T) {
	t.Run("trailing-secondary-error-suppressed-after-metadata", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "thinking"}, nil) {
					return
				}
				time.Sleep(30 * time.Millisecond)
			}}
			secErr := &types.ModelError{Class: types.ClassTransient, Provider: "b"}
			secondary := &fakeModel{name: "b", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, secErr)
			}}
			mw := New(HedgePolicy{Targets: hedgeTargets(primary, secondary), After: 20 * time.Millisecond})
			chunks, err := callWith(t, mw, runCtx("r-clean"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, secondary))
			if err != nil {
				t.Fatalf("err = %v, want nil after a clean primary", err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "thinking" {
				t.Fatalf("chunks = %v, want the primary's metadata chunk", chunks)
			}
		})
	})

	t.Run("trailing-secondary-error-surfaces-when-primary-empty", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				time.Sleep(30 * time.Millisecond)
			}}
			secErr := &types.ModelError{Class: types.ClassTransient, Provider: "b"}
			secondary := &fakeModel{name: "b", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, secErr)
			}}
			mw := New(HedgePolicy{Targets: hedgeTargets(primary, secondary), After: 20 * time.Millisecond})
			_, err := callWith(t, mw, runCtx("r-empty"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, secondary))
			if err != secErr {
				t.Fatalf("err = %v, want the secondary's trailing error %v", err, secErr)
			}
		})
	})
}

func TestHedgeRepairSecondary(t *testing.T) {
	t.Run("ineligible-target-skipped-and-counted", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				<-ctx.Done()
			}}
			var badCalled atomic.Int32
			bad := &fakeModel{name: "bad", prof: types.ModelProfile{
				Name:         "bad",
				Caps:         types.Caps{Streaming: true},
				LatencyClass: types.Batch,
			}, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				badCalled.Add(1)
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "bad"}, nil)
			}}
			good := &fakeModel{name: "good"}
			tel := &repairTel{}
			mw := New(HedgePolicy{
				Targets: hedgeTargets(primary, bad, good),
				After:   20 * time.Millisecond,
				Budget:  1,
			}, WithTelemetry(tel))
			chunks, err := callWith(t, mw, runCtx("r-refuse"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, bad, good))
			if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
				t.Fatalf("chunks = %v, err = %v, want the eligible target's ok", chunks, err)
			}
			if badCalled.Load() != 0 {
				t.Fatalf("batch target called %d times, want 0", badCalled.Load())
			}
			if got := tel.count(MetricRefused); got != 1 {
				t.Fatalf("refused = %d, want 1", got)
			}
			refused := tel.last(MetricRefused)
			if got := attrString(refused, "reason"); got != "batch" {
				t.Fatalf("refused reason = %q, want batch", got)
			}
			if got := attrString(refused, "class"); got != "permanent" {
				t.Fatalf("refused class = %q, want permanent", got)
			}
			if got := attrString(tel.last(MetricFired), "target"); got != "good" {
				t.Fatalf("fired target = %q, want good", got)
			}
			if got := attrString(tel.last(MetricWon), "target"); got != "good" {
				t.Fatalf("won target = %q, want good", got)
			}
		})
	})
}

func TestHedgeRepairCandidates(t *testing.T) {
	t.Run("candidates-first-entry-is-primary", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := &fakeModel{name: "a", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
				select {
				case <-ctx.Done():
				case <-time.After(100 * time.Millisecond):
					yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a-late"}, nil)
				}
			}}
			secondary := &fakeModel{name: "b"}
			tel := &repairTel{}
			mw := New(HedgePolicy{
				Candidates: func() []types.Model { return []types.Model{primary, secondary} },
				Targets:    hedgeTargets(secondary),
				After:      20 * time.Millisecond,
				Budget:     1,
			}, WithTelemetry(tel))
			chunks, err := callWith(t, mw, runCtx("r-cand"), types.ModelRequest{}, dispatchNext(primary.Generate, primary, secondary))
			if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
				t.Fatalf("chunks = %v, err = %v, want secondary ok", chunks, err)
			}
			if got := attrString(tel.last(MetricFired), "target"); got != "b" {
				t.Fatalf("fired target = %q, want b", got)
			}
		})
	})

	t.Run("max-extra-clamped-to-one", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			in   int
		}{
			{name: "above-one", in: 4},
			{name: "zero", in: 0},
			{name: "negative", in: -2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := newStep(HedgePolicy{MaxExtra: tc.in}).policy.MaxExtra; got != 1 {
					t.Fatalf("MaxExtra = %d, want 1", got)
				}
			})
		}
	})
}

func TestHedgeRepairPrimaryWinMetrics(t *testing.T) {
	t.Run("primary-win-emits-no-fired-or-won", func(t *testing.T) {
		primary := &fakeModel{name: "a"}
		secondary := &fakeModel{name: "b"}
		tel := &repairTel{}
		mw := New(HedgePolicy{Targets: hedgeTargets(primary, secondary), After: time.Hour}, WithTelemetry(tel))
		chunks, err := callWith(t, mw, runCtx("r-win"), types.ModelRequest{}, primary.Generate)
		if err != nil || len(chunks) != 1 || chunks[0].Delta != "ok" {
			t.Fatalf("chunks = %v, err = %v, want primary ok", chunks, err)
		}
		if got := tel.count(MetricFired); got != 0 {
			t.Fatalf("fired = %d, want 0 on an unfired hedge", got)
		}
		if got := tel.count(MetricWon); got != 0 {
			t.Fatalf("won = %d, want 0 on an unfired hedge", got)
		}
	})
}
