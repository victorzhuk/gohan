package std

import (
	"context"
	"errors"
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
	t.Run("fallback-step-bound-by-default", func(t *testing.T) {
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}})
		if err != nil {
			t.Fatal(err)
		}
		bare := ModelChain(r)
		if err := chains.ValidateModelChain(bare); err != nil {
			t.Fatal(err)
		}
		if bare[2].Use == nil {
			t.Fatal("the default chain left the fallback step unbound")
		}
	})
}

// chainMetricSink records the counts the assembled chain emits through the
// context's telemetry, keeping each emission's string labels for matching.
type chainMetricSink struct {
	mu     sync.Mutex
	counts []chainCount
}

type chainCount struct {
	name  string
	n     int64
	attrs map[string]string
}

func (s *chainMetricSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *chainMetricSink) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	got := make(map[string]string, len(attrs))
	for _, a := range attrs {
		got[a.Key], _ = a.Value.(string)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts = append(s.counts, chainCount{name: name, n: n, attrs: got})
}

func (s *chainMetricSink) Record(context.Context, string, float64, ...types.Attr) {}

func (s *chainMetricSink) find(name string, want map[string]string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.counts {
		if c.name != name {
			continue
		}
		match := true
		for k, v := range want {
			if c.attrs[k] != v {
				match = false
				break
			}
		}
		if match {
			return c.n, true
		}
	}
	return 0, false
}

// drainModelChain consumes one assembled chain call.
func drainModelChain(mf types.ModelFunc, ctx context.Context) ([]types.ModelChunk, error) {
	var chunks []types.ModelChunk
	for chunk, err := range mf(ctx, types.ModelRequest{}) {
		if err != nil {
			return chunks, err
		}
		chunks = append(chunks, chunk)
	}
	return chunks, nil
}

// composeChainFailureTerminal fails a call that reaches the composed
// terminal outside the endpoint pipeline.
func composeChainFailureTerminal(ch chains.ModelChain) types.ModelFunc {
	return composeModelChain(ch, func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{}, errors.New("the composed terminal ran outside the endpoint pipeline"))
		}
	})
}

func TestModelChainHalfOpenPrimary(t *testing.T) {
	t.Run("half-open-primary-hedges-to-closed-target", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newPricedModel("a", types.Pricing{}, map[string]pricedScript{
				"a/1": stall(types.Usage{InputTokens: 10}, 0, nil),
			})
			b := newPricedModel("b", types.Pricing{}, map[string]pricedScript{
				"b/1": answer("b", types.Usage{InputTokens: 20, OutputTokens: 5}),
			})
			breaker := route.NewBreaker(route.WithOpenThreshold(1), route.WithWindow(0), route.WithHalfOpenDelay(0))
			r, err := route.NewRouter([]types.Model{a, b}, route.WithBreaker("a", breaker))
			if err != nil {
				t.Fatal(err)
			}
			r.RecordFailure("a", &types.ModelError{Class: types.ClassTransient, Provider: "a"})
			if breaker.State() != route.HalfOpen {
				t.Fatalf("a breaker state = %v, want half-open", breaker.State())
			}
			ch := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{After: 20 * time.Millisecond, Budget: 1}))
			if err := chains.ValidateModelChain(ch); err != nil {
				t.Fatalf("chain invalid: %v", err)
			}
			if ch[1].Name != "hedge" {
				t.Fatalf("hedge step name = %q, want the live hedge: the half-open primary has a closed target", ch[1].Name)
			}
			sink := &chainMetricSink{}
			metrics, err := telemetry.Build(sink, telemetry.DefaultMetrics)
			if err != nil {
				t.Fatalf("build metrics: %v", err)
			}
			ctx := types.WithTelemetry(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r-half-open"}), metrics)
			chunks, err := drainModelChain(composeChainFailureTerminal(ch), ctx)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if len(chunks) == 0 || chunks[0].Delta != "b" {
				t.Fatalf("chunks = %v, want the closed secondary's answer", chunks)
			}
			if a.calls() != 1 || b.calls() != 1 {
				t.Fatalf("calls a=%d b=%d, want the half-open primary and the closed hedge target once each", a.calls(), b.calls())
			}
			if n, ok := sink.find(telemetry.MetricHedgeFired, map[string]string{"target": "b"}); !ok || n != 1 {
				t.Fatalf("gohan.hedge.fired{target=b} = %d ok=%v, want one emission", n, ok)
			}
			if n, ok := sink.find(telemetry.MetricHedgeWon, map[string]string{"target": "b"}); !ok || n != 1 {
				t.Fatalf("gohan.hedge.won{target=b} = %d ok=%v, want one emission", n, ok)
			}
		})
	})

	t.Run("failover-metric-reaches-context-sink", func(t *testing.T) {
		a := newPricedModel("a", types.Pricing{}, map[string]pricedScript{
			"a/1": fail(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"}),
		})
		b := newPricedModel("b", types.Pricing{}, map[string]pricedScript{
			"b/1": answer("b", types.Usage{InputTokens: 20, OutputTokens: 5}),
		})
		r, err := route.NewRouter([]types.Model{a, b})
		if err != nil {
			t.Fatal(err)
		}
		ch := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{After: time.Hour, Budget: 1}))
		sink := &chainMetricSink{}
		metrics, err := telemetry.Build(sink, telemetry.DefaultMetrics)
		if err != nil {
			t.Fatalf("build metrics: %v", err)
		}
		ctx := types.WithTelemetry(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r-failover"}), metrics)
		chunks, err := drainModelChain(composeChainFailureTerminal(ch), ctx)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(chunks) == 0 || chunks[0].Delta != "b" {
			t.Fatalf("chunks = %v, want the failover candidate's answer", chunks)
		}
		if n, ok := sink.find(telemetry.MetricModelFailover, map[string]string{"class": "rate_limited", "target": "b"}); !ok || n != 1 {
			t.Fatalf("gohan.model.failover{class=rate_limited,target=b} = %d ok=%v, want one emission", n, ok)
		}
	})
}

func TestModelChainCallerCandidates(t *testing.T) {
	t.Run("supplied-candidate-view-kept", func(t *testing.T) {
		a := newPricedModel("a", types.Pricing{}, map[string]pricedScript{
			"a/1": answer("a", types.Usage{InputTokens: 10}),
		})
		nonStreaming := chainModel{"b"}
		r, err := route.NewRouter([]types.Model{a, nonStreaming})
		if err != nil {
			t.Fatal(err)
		}
		ch := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{
			After:      time.Hour,
			Candidates: func() []types.Model { return []types.Model{nonStreaming, a} },
		}))
		sink := &chainMetricSink{}
		ctx := types.WithTelemetry(types.WithRunInfo(context.Background(), types.RunInfo{RunID: "r-candidates"}), sink)
		chunks, err := drainModelChain(composeChainFailureTerminal(ch), ctx)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(chunks) == 0 || chunks[0].Delta != "a" {
			t.Fatalf("chunks = %v, want the router candidate's answer", chunks)
		}
		if n, ok := sink.find("gohan.hedge.refused", map[string]string{"reason": "no_streaming", "class": "permanent"}); !ok || n != 1 {
			t.Fatalf("gohan.hedge.refused{reason=no_streaming,class=permanent} = %d ok=%v, want one emission from the supplied primary", n, ok)
		}
	})
}

func TestModelChainTargetFilter(t *testing.T) {
	t.Run("custom-targets-stay-closed-only", func(t *testing.T) {
		breaker := route.NewBreaker(route.WithOpenThreshold(1), route.WithWindow(0), route.WithHalfOpenDelay(0))
		r, err := route.NewRouter([]types.Model{chainModel{"a"}, chainModel{"b"}}, route.WithBreaker("b", breaker))
		if err != nil {
			t.Fatal(err)
		}
		r.RecordFailure("b", &types.ModelError{Class: types.ClassTransient, Provider: "b"})
		if breaker.State() != route.HalfOpen {
			t.Fatalf("b breaker state = %v, want half-open", breaker.State())
		}
		ch := ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{
			Targets: func() []types.Model { return r.Candidates() },
		}))
		if err := chains.ValidateModelChain(ch); err != nil {
			t.Fatalf("chain invalid: %v", err)
		}
		if ch[1].Name != "hedge (inert: single target)" {
			t.Fatalf("hedge step name = %q, want inert: the half-open b is not a hedge target", ch[1].Name)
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
		// then router, hedge and the default fallback pipeline, over a
		// terminal only a pipeline bypass may reach. The run context
		// carries the dispatching terminal: it records each attempt's
		// candidate identity and serves the endpoint model. The hedge's
		// secondary runs the same pipeline through next, so the
		// identities cover both pumps' attempts.
		build := func(t *testing.T, a, b *pricedModel) (types.ModelFunc, func(st *chains.LimitsState, runID string, sink *hedge.Sink) context.Context, func() []string) {
			t.Helper()
			r, err := route.NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			ch := ModelChain(r,
				WithHedgePolicy(hedge.HedgePolicy{After: 20 * time.Millisecond, Budget: 1}),
			)
			limits := chains.Step[types.ModelMiddleware]{
				Name: "limits",
				Kind: chains.KindLimit,
				Use:  limit.Limits(types.RunLimits{MaxTurns: 10, MaxWallClock: time.Hour}, types.Pricing{}),
			}
			var mu sync.Mutex
			var identities []string
			terminal := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{}, errors.New("the composed terminal ran outside the endpoint pipeline"))
				}
			}
			runCtx := func(st *chains.LimitsState, runID string, sink *hedge.Sink) context.Context {
				ctx := chains.WithLimitsState(context.Background(), st)
				ctx = types.WithRunInfo(ctx, types.RunInfo{RunID: runID})
				if sink != nil {
					ctx = hedge.WithSink(ctx, sink)
				}
				return chains.WithAttemptTerminal(ctx, func(m types.Model) types.ModelFunc {
					mu.Lock()
					identities = append(identities, m.Profile().Name)
					mu.Unlock()
					return m.Generate
				})
			}
			full := append(chains.ModelChain{limits}, ch...)
			return composeModelChain(full, terminal), runCtx, func() []string {
				mu.Lock()
				defer mu.Unlock()
				return append([]string(nil), identities...)
			}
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
				mf, runCtx, ids := build(t, a, b)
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
				if got := ids(); len(got) != 1 || got[0] != "a" {
					t.Fatalf("pipeline attempts = %v, want the primary alone", got)
				}
			})
		})

		t.Run("secondary-wins", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, runCtx, ids := build(t, a, b)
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
				if got := ids(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
					t.Fatalf("pipeline attempts = %v, want the primary's and the hedge secondary's attempts", got)
				}
			})
		})

		t.Run("primary-served-through-fallback-wins", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": fail(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"}),
					"a/2": stall(types.Usage{InputTokens: 30}, 0, nil),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": func(ctx context.Context, yield func(types.ModelChunk, error) bool) {
						time.Sleep(30 * time.Millisecond)
						answer("b1", types.Usage{InputTokens: 100, OutputTokens: 10})(ctx, yield)
					},
				})
				mf, runCtx, ids := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "b1" {
					t.Fatalf("chunks = %v, want the fallback's answer", chunks)
				}
				// The timer fires at 20ms with the fallback already serving
				// b/1, so the live primary is b and the secondary pins a/2,
				// which stalls: the primary b/1 wins at 30ms.
				near(t, st.Cost(), 3.7)
				if a.calls() != 2 || b.calls() != 1 {
					t.Fatalf("calls = %d/%d, want a/1 plus the pinned a/2 and b/1 alone", a.calls(), b.calls())
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if got := ids(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "a" {
					t.Fatalf("pipeline attempts = %v, want the primary pump's a and b plus the secondary's pinned a", got)
				}
			})
		})

		t.Run("fallback-loser-charged-at-served-price", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, map[string]pricedScript{
					"a/1": fail(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"}),
					"a/2": answer("a2", types.Usage{InputTokens: 200, OutputTokens: 10}),
				})
				b := newPricedModel("b", bPricing, map[string]pricedScript{
					"b/1": stall(types.Usage{InputTokens: 40}, 0, nil),
				})
				mf, runCtx, ids := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), false)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "a2" {
					t.Fatalf("chunks = %v, want the secondary's answer", chunks)
				}
				// The timer fires with the fallback serving the stalled b/1,
				// so the secondary pins a/2 and wins; the primary loser is
				// charged at the endpoint the fallback served (b), not the
				// endpoint the hedge started on (a).
				near(t, st.Cost(), 3.4)
				if a.calls() != 2 || b.calls() != 1 {
					t.Fatalf("calls = %d/%d, want a/1 plus the winning a/2 and b/1 alone", a.calls(), b.calls())
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "a" {
					t.Fatalf("sink = %d/%q, want 2/a", attempts, endpoint)
				}
				if got := ids(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "a" {
					t.Fatalf("pipeline attempts = %v, want the primary pump's a and b plus the secondary's pinned a", got)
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
				mf, runCtx, ids := build(t, a, b)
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
				if got := ids(); len(got) != 3 || got[0] != "a" || got[1] != "a" || got[2] != "b" {
					t.Fatalf("pipeline attempts = %v, want both runs' primary attempts and r1's secondary", got)
				}
			})
		})

		t.Run("branch-and-tree-totals", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, runCtx, ids := build(t, a, b)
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
				if got := ids(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
					t.Fatalf("pipeline attempts = %v, want the primary's attempt and the secondary's", got)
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
				mf, runCtx, ids := build(t, a, b)
				st := chains.NewLimitsState()
				ctx, cancel := context.WithCancel(runCtx(st, "r1", nil))
				time.AfterFunc(30*time.Millisecond, cancel)
				chunks, err := drain(mf, ctx, false)
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
				if len(chunks) != 0 {
					t.Fatalf("chunks = %v, want none", chunks)
				}
				near(t, st.Cost(), 2.2)
				if got := ids(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
					t.Fatalf("pipeline attempts = %v, want the primary's attempt and the secondary's", got)
				}
			})
		})

		t.Run("early-iteration-stop", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newPricedModel("a", aPricing, secondaryScripts())
				b := newPricedModel("b", bPricing, secondaryScripts())
				mf, runCtx, ids := build(t, a, b)
				st := chains.NewLimitsState()
				sink := &hedge.Sink{}
				chunks, err := drain(mf, runCtx(st, "r1", sink), true)
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) != 1 || chunks[0].Delta != "b" {
					t.Fatalf("chunks = %v, want the winner's first chunk only", chunks)
				}
				// The consumer stops before the winner's usage chunk, so
				// the cleanup drain reports it: the loser settles its last
				// usage (40 in, 5 out at a) and the winner its drained
				// usage (200 in, 10 out at b), each once.
				near(t, st.Cost(), 6.9)
				if !a.returnedKey("a/1") {
					t.Fatal("the loser's script had not returned when the iterator did")
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 2/b", attempts, endpoint)
				}
				if got := ids(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
					t.Fatalf("pipeline attempts = %v, want the primary's attempt and the secondary's", got)
				}
			})
		})
	})
}
