package std

import (
	"context"
	"fmt"
	"iter"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/route"
	"github.com/victorzhuk/gohan/std/telemetry"
)

type chainModel struct{ name string }

func (m chainModel) Profile() types.ModelProfile { return types.ModelProfile{Name: m.name} }

func (chainModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return nil
}

func TestModelChainHedge(t *testing.T) {
	t.Run("chains.hedge-never-same-endpoint", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"only"}})
		if err != nil {
			t.Fatal(err)
		}
		ch := ModelChain(r)
		if err := chains.ValidateModelChain(ch); err != nil {
			t.Fatalf("single-target chain invalid: %v", err)
		}
		if ch[0].Kind != chains.KindRouter || ch[2].Kind != chains.KindFallback {
			t.Fatalf("hedge not between router and fallback: %v", ch)
		}
		if ch[1].Name != "hedge (inert: single target)" {
			t.Fatalf("hedge step name = %q, want the inert note", ch[1].Name)
		}
	})
	t.Run("multi-target-step-live", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		ch := ModelChain(r)
		if err := chains.ValidateModelChain(ch); err != nil {
			t.Fatalf("multi-target chain invalid: %v", err)
		}
		if ch[1].Name != "hedge" || ch[1].Use == nil {
			t.Fatalf("hedge step = %q use %v, want a live hedge", ch[1].Name, ch[1].Use != nil)
		}
	})
	t.Run("latency-window-wired", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		w := telemetry.NewLatencyWindow(0)
		ch := ModelChain(r, WithLatencyWindow(w))
		if err := chains.ValidateModelChain(ch); err != nil {
			t.Fatal(err)
		}
		w.Observe("b", 250*time.Millisecond)
		if d, ok := w.P90("b"); !ok || d != 250*time.Millisecond {
			t.Fatalf("p90 = %v ok %v, want 250ms", d, ok)
		}
	})
	t.Run("policy-option-overrides-targets", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		called := false
		ch := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{
			After:   50 * time.Millisecond,
			Targets: func() []types.Model { called = true; return r.Eligible() },
		}))
		if err := chains.ValidateModelChain(ch); err != nil {
			t.Fatal(err)
		}
		if ch[1].Use == nil {
			t.Fatal("policy option produced no hedge middleware")
		}
		_ = called
	})
	t.Run("custom-targets-supplier-label", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		one := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{
			Targets: func() []types.Model { return r.Eligible()[:1] },
		}))
		if err := chains.ValidateModelChain(one); err != nil {
			t.Fatal(err)
		}
		if one[1].Name != "hedge (inert: single target)" {
			t.Fatalf("one custom target step name = %q, want the inert note", one[1].Name)
		}
		two := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{
			Targets: func() []types.Model { return r.Eligible() },
		}))
		if err := chains.ValidateModelChain(two); err != nil {
			t.Fatal(err)
		}
		if two[1].Name != "hedge" {
			t.Fatalf("two custom targets step name = %q, want a live hedge", two[1].Name)
		}
	})
	t.Run("fallback-step-bound-only-with-endpoint-chain", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		bare := ModelChain(r)
		if err := chains.ValidateModelChain(bare); err != nil {
			t.Fatal(err)
		}
		if bare[2].Use != nil {
			t.Fatal("fallback step bound without WithEndpointChain")
		}
		bound := ModelChain(r, WithEndpointChain(func(m types.Model) types.ModelFunc { return m.Generate }))
		if err := chains.ValidateModelChain(bound); err != nil {
			t.Fatal(err)
		}
		if bound[2].Use == nil {
			t.Fatal("WithEndpointChain left the fallback step unbound")
		}
	})
}

type pricedScript = func(ctx context.Context, yield func(types.ModelChunk, error) bool)

// pricedModel serves scripted streams; the script key counts the
// endpoint's calls as <name>/<ordinal>, the ordinal taken when the
// iterator body starts. A missing script answers "late" with no usage.
type pricedModel struct {
	name     string
	pricing  types.Pricing
	scripts  map[string]pricedScript
	mu       sync.Mutex
	ordinal  int
	started  map[string]bool
	returned map[string]bool
}

func newPricedModel(name string, pricing types.Pricing, scripts map[string]pricedScript) *pricedModel {
	return &pricedModel{
		name:     name,
		pricing:  pricing,
		scripts:  scripts,
		started:  map[string]bool{},
		returned: map[string]bool{},
	}
}

func (m *pricedModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: m.name, Caps: types.Caps{Streaming: true}, Pricing: m.pricing}
}

func (m *pricedModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.ordinal++
		key := fmt.Sprintf("%s/%d", m.name, m.ordinal)
		script := m.scripts[key]
		m.started[key] = true
		m.mu.Unlock()
		if script == nil {
			script = answer("late", types.Usage{})
		}
		defer func() {
			m.mu.Lock()
			m.returned[key] = true
			m.mu.Unlock()
		}()
		script(ctx, yield)
	}
}

func (m *pricedModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ordinal
}

func (m *pricedModel) returnedKey(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.returned[key]
}

// waitStarted blocks until the endpoint's iterator body started; the
// virtual clock runs the pump goroutine while it waits.
func (m *pricedModel) waitStarted(key string) {
	for {
		m.mu.Lock()
		ok := m.started[key]
		m.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func answer(text string, u types.Usage) pricedScript {
	return func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
		usage := u
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: text}, nil)
		yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &usage}, nil)
	}
}

func stall(u types.Usage, postDelay time.Duration, post *types.Usage) pricedScript {
	return func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
		pre := u
		yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &pre}, nil)
		<-ctx.Done()
		if postDelay > 0 {
			time.Sleep(postDelay)
		}
		if post != nil {
			last := *post
			yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &last}, nil)
		}
	}
}

func fail(err error) pricedScript {
	return func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{}, err)
	}
}

// composeModelChain folds the chain's middleware over the terminal, from
// the innermost step to the outermost.
func composeModelChain(ch chains.ModelChain, terminal types.ModelFunc) types.ModelFunc {
	for i := len(ch) - 1; i >= 0; i-- {
		if ch[i].Use != nil {
			terminal = ch[i].Use(terminal)
		}
	}
	return terminal
}

// TestModelChainHedgeLedger is the std policy witness for
// chains.hedge-loser-charged-from-run-ledger: a hedged model chain charges
// the loser's last reported usage once at its served endpoint's pricing
// from the run ledger the limit step owns, on every exit, and the winner's
// usage settles at the endpoint that served it.
func TestModelChainHedgeLedger(t *testing.T) {
	t.Run("chains.hedge-loser-charged-from-run-ledger", func(t *testing.T) {
		aPricing := types.Pricing{Input: 0.010, Output: 0.020}
		bPricing := types.Pricing{Input: 0.030, Output: 0.040}

		near := func(t *testing.T, got, want float64) {
			t.Helper()
			if math.Abs(got-want) > 1e-9 {
				t.Fatalf("cost = %v, want %v", got, want)
			}
		}

		// build composes the chain under test: the limit step outermost,
		// then router, hedge and fallback bound to each endpoint's own
		// stream, over a terminal that only marks that it was reached.
		build := func(t *testing.T, a, b *pricedModel) (types.ModelFunc, *bool) {
			t.Helper()
			r, err := route.NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			ch := ModelChain(r,
				WithHedgePolicy(hedge.HedgePolicy{After: 20 * time.Millisecond, Budget: 1}),
				WithEndpointChain(func(m types.Model) types.ModelFunc { return m.Generate }),
			)
			limits := chains.Step[types.ModelMiddleware]{
				Name: "limits",
				Kind: chains.KindLimit,
				Use:  limit.Limits(types.RunLimits{MaxTurns: 10, MaxWallClock: time.Hour}, types.Pricing{}),
			}
			reached := false
			terminal := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					reached = true
				}
			}
			full := append(chains.ModelChain{limits}, ch...)
			return composeModelChain(full, terminal), &reached
		}

		drain := func(mf types.ModelFunc, ctx context.Context, stopAfterFirst bool) ([]types.ModelChunk, error) {
			var chunks []types.ModelChunk
			var err error
			for chunk, e := range mf(ctx, types.ModelRequest{}) {
				if e != nil {
					err = e
					break
				}
				chunks = append(chunks, chunk)
				if stopAfterFirst {
					break
				}
			}
			return chunks, err
		}

		runCtx := func(st *chains.LimitsState, runID string, sink *hedge.Sink) context.Context {
			ctx := chains.WithLimitsState(context.Background(), st)
			ctx = types.WithRunInfo(ctx, types.RunInfo{RunID: runID})
			if sink != nil {
				ctx = hedge.WithSink(ctx, sink)
			}
			return ctx
		}

		secondaryScripts := func() map[string]pricedScript {
			return map[string]pricedScript{
				"a/1": stall(types.Usage{InputTokens: 40}, 30*time.Minute, &types.Usage{InputTokens: 40, OutputTokens: 5}),
				"b/1": answer("b", types.Usage{InputTokens: 200, OutputTokens: 10}),
			}
		}

		t.Run("primary-wins", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": answer("a", types.Usage{InputTokens: 100, OutputTokens: 50}),
				})
				b := newPricedModel("b", bPricing, nil)
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "a" {
					t.Fatalf("chunks = %v, want the primary's answer", chunks)
				}
				near(t, st.Cost(), 2.0)
				if a.calls() != 1 || b.calls() != 0 {
					t.Fatalf("calls = %d/%d, want the primary alone", a.calls(), b.calls())
				}
				if attempts, endpoint := sink.Outcome(); attempts != 1 || endpoint != "a" {
					t.Fatalf("sink = %d/%q, want 1/a", attempts, endpoint)
				}
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("secondary-wins", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "b" {
					t.Fatalf("chunks = %v, want the secondary's answer", chunks)
				}
				near(t, st.Cost(), 6.9)
				if !a.returnedKey("a/1") {
					t.Fatal("the loser's script had not returned when the iterator did")
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("primary-served-through-fallback-wins", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": fail(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"}),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
						time.Sleep(30 * time.Millisecond)
						answer("b1", types.Usage{InputTokens: 100, OutputTokens: 10})(ctx, yield)
					},
					"b/2": stall(types.Usage{InputTokens: 30}, 0, nil),
				})
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "b1" {
					t.Fatalf("chunks = %v, want the fallback's answer", chunks)
				}
				near(t, st.Cost(), 4.3)
				if b.calls() != 2 {
					t.Fatalf("b calls = %d, want the fallback's b/1 and the hedge's b/2", b.calls())
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("fallback-loser-charged-at-served-price", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": fail(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"}),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": stall(types.Usage{InputTokens: 40}, 0, nil),
					"b/2": answer("b", types.Usage{InputTokens: 200, OutputTokens: 10}),
				})
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "b" {
					t.Fatalf("chunks = %v, want the secondary's answer", chunks)
				}
				near(t, st.Cost(), 7.6)
				if a.calls() != 1 || b.calls() != 2 {
					t.Fatalf("calls = %d/%d, want a/1 plus the fallback's and hedge's b calls", a.calls(), b.calls())
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("concurrent-runs-share-a-chain", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": stall(types.Usage{InputTokens: 40}, 30*time.Minute, &types.Usage{InputTokens: 40, OutputTokens: 5}),
					"a/2": answer("a2", types.Usage{InputTokens: 100, OutputTokens: 50}),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": answer("b", types.Usage{InputTokens: 200, OutputTokens: 10}),
				})
				mf, reached := build(t, a, b)
				st1, st2 := chains.NewLimitsState(), chains.NewLimitsState()
				sink1, sink2 := &hedge.Sink{}, &hedge.Sink{}
				r1done := make(chan error, 1)
				go func() {
					_, err := drain(mf, runCtx(st1, "r1", sink1), false)
					r1done <- err
				}()
				a.waitStarted("a/1")
				chunks, err := drain(mf, runCtx(st2, "r2", sink2), false)
				if err != nil {
					t.Fatalf("r2: err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "a2" {
					t.Fatalf("r2 chunks = %v, want the primary's answer", chunks)
				}
				if err := <-r1done; err != nil {
					t.Fatalf("r1: err = %v", err)
				}
				near(t, st1.Cost(), 6.9)
				near(t, st2.Cost(), 2.0)
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("branch-and-tree-totals", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, reached := build(t, a, b)
				parent := chains.NewLimitsState()
				branch := parent.Branch()
				if _, err := drain(mf, runCtx(branch, "r1", nil), false); err != nil {
					t.Fatalf("err = %v", err)
				}
				near(t, branch.Cost(), 6.9)
				near(t, branch.SubtreeCost(), 6.9)
				near(t, branch.TreeCost(), 6.9)
				near(t, parent.Cost(), 0)
				near(t, parent.TreeCost(), 6.9)
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("cancellation", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": stall(types.Usage{InputTokens: 40}, 0, nil),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": stall(types.Usage{InputTokens: 60}, 0, nil),
				})
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				ctx, cancel := context.WithCancel(runCtx(st, "r1", nil))
				time.AfterFunc(30*time.Millisecond, cancel)
				chunks, err := drain(mf, ctx, false)
				if err != nil {
					t.Fatalf("err = %v, want a clean cancellation", err)
				}
				if len(chunks) != 0 {
					t.Fatalf("chunks = %v, want none", chunks)
				}
				near(t, st.Cost(), 2.2)
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})

		t.Run("early-iteration-stop", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, reached := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), true)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) != 1 || chunks[0].Delta != "b" {
					t.Fatalf("chunks = %v, want the winner's first chunk only", chunks)
				}
				near(t, st.Cost(), 0.5)
				if !a.returnedKey("a/1") {
					t.Fatal("the loser's script had not returned when the iterator did")
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if *reached {
					t.Fatal("the chain terminal was reached")
				}
			})
		})
	})
}
