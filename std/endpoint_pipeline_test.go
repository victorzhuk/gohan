package std

import (
	"context"
	"errors"
	"iter"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/retry"
	"github.com/victorzhuk/gohan/std/route"
)

// pipelineTrace records the witness events in entry order.
type pipelineTrace struct {
	mu     sync.Mutex
	events []string
}

func (t *pipelineTrace) add(event string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, event)
}

func (t *pipelineTrace) got() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.events...)
}

// cappedModel re-profiles a priced model with a live admission cap, so
// the pipeline installs an admission handle.
type cappedModel struct {
	*pricedModel
	profile types.ModelProfile
}

func (m cappedModel) Profile() types.ModelProfile { return m.profile }

// pipelineTerminal is the dispatching terminal witness: it records the
// candidate identity of every attempt the pipeline selects, asserts both
// handles the canonical middlewares installed, and serves the endpoint
// model's own stream.
func pipelineTerminal(t *testing.T, tr *pipelineTrace) chains.AttemptTerminalBuilder {
	t.Helper()
	return func(m types.Model) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				_, hasBreaker := route.AttemptBreakerFrom(ctx)
				_, hasAdmission := limit.AdmissionFrom(ctx)
				if !hasBreaker || !hasAdmission {
					t.Errorf("attempt %s: breaker %v admission %v, want both handles", m.Profile().Name, hasBreaker, hasAdmission)
				}
				tr.add("attempt " + m.Profile().Name)
				for chunk, err := range m.Generate(ctx, req) {
					if !yield(chunk, err) {
						return
					}
				}
			}
		}
	}
}

// capped re-profiles a priced model with a live admission cap, so the
// pipeline installs an admission handle.
func capped(name string, scripts map[string]pricedScript) cappedModel {
	return cappedModel{
		pricedModel: newPricedModel(name, types.Pricing{}, scripts),
		profile:     types.ModelProfile{Name: name, MaxInFlight: 1},
	}
}

// TestStandardChainCanonicalOrder is the std owner witness for
// chains.standard-chain-canonical-order: the assembled chain runs every
// candidate through the canonical per-endpoint pipeline, the user slot
// composes over the gated terminal inside the retry, and the terminal spy
// records one identity per provider invocation.
func TestStandardChainCanonicalOrder(t *testing.T) {
	t.Run("chains.standard-chain-canonical-order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			build := func(t *testing.T, tr *pipelineTrace, a, b types.Model, opts ...ChainOption) types.ModelFunc {
				t.Helper()
				r, err := route.NewRouter([]types.Model{a, b})
				if err != nil {
					t.Fatal(err)
				}
				ch := ModelChain(r, opts...)
				user := chains.Step[types.ModelMiddleware]{
					Name: "witness-user",
					Kind: chains.KindUser,
					Use: func(next types.ModelFunc) types.ModelFunc {
						return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
							return func(yield func(types.ModelChunk, error) bool) {
								tr.add("user")
								for chunk, err := range next(ctx, req) {
									if !yield(chunk, err) {
										return
									}
								}
							}
						}
					},
				}
				return composeModelChain(append(chains.ModelChain{user}, ch...), func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						yield(types.ModelChunk{}, context.Canceled)
					}
				})
			}
			drain := func(t *testing.T, mf types.ModelFunc, tr *pipelineTrace, wantChunks []string) {
				t.Helper()
				ctx := chains.WithAttemptTerminal(context.Background(), pipelineTerminal(t, tr))
				var deltas []string
				for chunk, err := range mf(ctx, types.ModelRequest{}) {
					if err != nil {
						t.Fatalf("call: %v", err)
					}
					if chunk.Kind == types.DeltaText {
						deltas = append(deltas, chunk.Delta)
					}
				}
				if len(deltas) != len(wantChunks) {
					t.Fatalf("chunks = %v, want %v", deltas, wantChunks)
				}
				for i, want := range wantChunks {
					if deltas[i] != want {
						t.Fatalf("chunk %d = %q, want %q", i, deltas[i], want)
					}
				}
			}

			transient := &types.ModelError{Class: types.ClassTransient, Provider: "a"}
			rateLimited := &types.ModelError{Class: types.ClassRateLimited, Provider: "a"}

			// Default chain: the transient failure re-enters the gated
			// terminal for the same candidate, so the retry sits outside
			// the terminal and every invocation carries both handles.
			tr := &pipelineTrace{}
			a := capped("a", map[string]pricedScript{
				"a/1": fail(transient),
				"a/2": answer("a2", types.Usage{}),
			})
			drain(t, build(t, tr, a, capped("b", nil)), tr, []string{"a2"})
			want := []string{"user", "attempt a", "attempt a"}
			if got := tr.got(); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
				t.Fatalf("trace = %v, want %v", got, want)
			}

			// Custom endpoint chain: the callback composes over the gated
			// terminal — the spy is reached through it — inside the retry.
			tr2 := &pipelineTrace{}
			endpointChain := func(m types.Model) types.ModelFunc {
				name := m.Profile().Name
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						tr2.add("inner " + name)
						for chunk, err := range m.Generate(ctx, req) {
							if !yield(chunk, err) {
								return
							}
						}
					}
				}
			}
			a2 := capped("a", map[string]pricedScript{
				"a/1": fail(transient),
				"a/2": answer("a2", types.Usage{}),
			})
			drain(t, build(t, tr2, a2, capped("b", nil), WithEndpointChain(endpointChain)), tr2, []string{"a2"})
			want2 := []string{"user", "inner a", "attempt a", "inner a", "attempt a"}
			if got := tr2.got(); len(got) != len(want2) || got[0] != want2[0] || got[1] != want2[1] || got[2] != want2[2] || got[3] != want2[3] || got[4] != want2[4] {
				t.Fatalf("trace = %v, want %v", got, want2)
			}

			// Failover: a rate-limited candidate never retries, the
			// fallback moves to the second provider, and the spy records
			// one identity per candidate.
			tr3 := &pipelineTrace{}
			a3 := capped("a", map[string]pricedScript{
				"a/1": fail(rateLimited),
			})
			b3 := capped("b", map[string]pricedScript{
				"b/1": answer("b1", types.Usage{}),
			})
			drain(t, build(t, tr3, a3, b3), tr3, []string{"b1"})
			want3 := []string{"user", "attempt a", "attempt b"}
			if got := tr3.got(); len(got) != len(want3) || got[0] != want3[0] || got[1] != want3[1] || got[2] != want3[2] {
				t.Fatalf("trace = %v, want %v", got, want3)
			}
		})
	})
}

// newEndpointChain assembles the default model chain over two models with
// a sentinel downstream the candidate terminal must never reach.
func newEndpointChain(t *testing.T, a, b types.Model, opts ...ChainOption) (types.ModelFunc, *route.Router) {
	t.Helper()
	r, err := route.NewRouter([]types.Model{a, b})
	if err != nil {
		t.Fatal(err)
	}
	mf := composeModelChain(ModelChain(r, opts...), func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{}, errors.New("composed downstream reached: the candidate terminal must serve its own model"))
		}
	})
	return mf, r
}

// drainPipeline consumes one call and reports its text deltas.
func drainPipeline(t *testing.T, mf types.ModelFunc, ctx context.Context) []string {
	t.Helper()
	var deltas []string
	for chunk, err := range mf(ctx, types.ModelRequest{}) {
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if chunk.Kind == types.DeltaText {
			deltas = append(deltas, chunk.Delta)
		}
	}
	return deltas
}

// stackSpyTerminal witnesses a hook-driven attempt: the breaker handle
// installs, the registry admission does not — the stack hook replaces it —
// and no admission hook survives into the admitted region.
func stackSpyTerminal(t *testing.T, tr *pipelineTrace) chains.AttemptTerminalBuilder {
	t.Helper()
	return func(m types.Model) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				_, hasBreaker := route.AttemptBreakerFrom(ctx)
				_, hasRegistry := limit.AdmissionFrom(ctx)
				_, hasHook := chains.AttemptAdmissionFrom(ctx)
				if !hasBreaker || hasRegistry || hasHook {
					t.Errorf("attempt %s: breaker %v registry %v hook %v, want the breaker only", m.Profile().Name, hasBreaker, hasRegistry, hasHook)
				}
				tr.add("attempt " + m.Profile().Name)
				for chunk, err := range m.Generate(ctx, req) {
					if !yield(chunk, err) {
						return
					}
				}
			}
		}
	}
}

// TestEndpointLeaseReleasedOnPanic proves the admission gate releases an
// owned half-open probe when the provider panics.
func TestEndpointLeaseReleasedOnPanic(t *testing.T) {
	t.Run("half-open-probe-released", func(t *testing.T) {
		breaker := route.NewBreaker(route.WithOpenThreshold(1), route.WithWindow(0), route.WithHalfOpenDelay(0))
		boomed := newPricedModel("a", types.Pricing{}, map[string]pricedScript{
			"a/1": func(context.Context, func(types.ModelChunk, error) bool) {
				panic("provider panic")
			},
		})
		r, err := route.NewRouter([]types.Model{boomed, capped("b", nil)}, route.WithBreaker("a", breaker))
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		breaker.Record(&types.ModelError{Class: types.ClassTransient, Provider: "a"})
		mf := composeModelChain(ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{Disabled: true})), func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, errors.New("unexpected downstream"))
			}
		})
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("provider panic did not propagate")
				}
			}()
			for chunk, err := range mf(context.Background(), types.ModelRequest{}) {
				t.Fatalf("unexpected output before provider panic: chunk=%+v err=%v", chunk, err)
			}
		}()
		lease, ok := breaker.Admit()
		if !ok {
			t.Fatal("half-open probe leaked after panic")
		}
		lease.Release()
	})
}

// TestEndpointStandaloneCandidate proves the no-builder candidate serves
// through its own model stream: the fallback moves a to b and every
// candidate's terminal is bound to that candidate, never to the composed
// downstream.
func TestEndpointStandaloneCandidate(t *testing.T) {
	t.Run("standalone", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// A rate-limited candidate never retries on its own endpoint,
			// so the call fails over to b: each candidate's terminal is
			// that candidate's own model stream.
			rateLimited := &types.ModelError{Class: types.ClassRateLimited, Provider: "a"}
			a := capped("a", map[string]pricedScript{"a/1": fail(rateLimited)})
			b := capped("b", map[string]pricedScript{"b/1": answer("b1", types.Usage{})})
			mf, _ := newEndpointChain(t, a, b)
			deltas := drainPipeline(t, mf, context.Background())
			if !slices.Equal(deltas, []string{"b1"}) {
				t.Fatalf("deltas = %v, want the second candidate's answer", deltas)
			}
			if a.calls() != 1 || b.calls() != 1 {
				t.Fatalf("provider calls a=%d b=%d, want one each — every terminal bound to its own model", a.calls(), b.calls())
			}
		})
	})
}

// TestEndpointRetryAfterWait proves the assembled retry on the fake
// clock: a provider Retry-After waits the policy ceiling, and a failure
// without provider metadata waits the plain exponential backoff.
func TestEndpointRetryAfterWait(t *testing.T) {
	buildTimed := func(t *testing.T, retryAfter time.Duration, start, wake *time.Time) types.ModelFunc {
		t.Helper()
		a := cappedModel{
			pricedModel: newPricedModel("a", types.Pricing{}, map[string]pricedScript{
				"a/1": func(ctx context.Context, y func(types.ModelChunk, error) bool) {
					*start = time.Now()
					fail(&types.ModelError{Class: types.ClassTransient, Provider: "a", RetryAfter: retryAfter})(ctx, y)
				},
				"a/2": func(ctx context.Context, y func(types.ModelChunk, error) bool) {
					*wake = time.Now()
					answer("a2", types.Usage{})(ctx, y)
				},
			}),
			profile: types.ModelProfile{Name: "a", MaxInFlight: 1},
		}
		mf, _ := newEndpointChain(t, a, capped("b", nil), WithHedgePolicy(hedge.HedgePolicy{Disabled: true}))
		return mf
	}
	t.Run("provider delay capped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var start, wake time.Time
			mf := buildTimed(t, 10*time.Second, &start, &wake)
			deltas := drainPipeline(t, mf, context.Background())
			if !slices.Equal(deltas, []string{"a2"}) {
				t.Fatalf("deltas = %v, want the retried answer", deltas)
			}
			if got := wake.Sub(start); got != retry.DefaultMaxBackoff {
				t.Fatalf("retry waited %v, want the provider delay capped at %v", got, retry.DefaultMaxBackoff)
			}
		})
	})
	t.Run("default backoff without metadata", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var start, wake time.Time
			mf := buildTimed(t, 0, &start, &wake)
			deltas := drainPipeline(t, mf, context.Background())
			if !slices.Equal(deltas, []string{"a2"}) {
				t.Fatalf("deltas = %v, want the retried answer", deltas)
			}
			if got := wake.Sub(start); got != retry.DefaultBackoff {
				t.Fatalf("retry waited %v, want the default exponential backoff %v", got, retry.DefaultBackoff)
			}
		})
	})
}

// TestEndpointStackHandles covers the run-context handles the assembled
// pipeline consumes: the stack hook replaces the registry admission, a
// caller cancellation after the grant surfaces the cause and releases the
// slot, and the successor wrapper reroutes only after the primary's slot
// released.
func TestEndpointStackHandles(t *testing.T) {
	transient := &types.ModelError{Class: types.ClassTransient, Provider: "a"}

	t.Run("hook replaces registry admission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var wraps []string
			hook := func(p types.ModelProfile, key string, next types.ModelFunc) types.ModelFunc {
				wraps = append(wraps, p.Name+"/"+key)
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						for chunk, err := range next(ctx, req) {
							if !yield(chunk, err) {
								return
							}
						}
					}
				}
			}
			tr := &pipelineTrace{}
			a := capped("a", map[string]pricedScript{
				"a/1": fail(transient),
				"a/2": answer("a2", types.Usage{}),
			})
			mf, _ := newEndpointChain(t, a, capped("b", nil))
			ctx := chains.WithAttemptTerminal(context.Background(), stackSpyTerminal(t, tr))
			ctx = chains.WithAttemptAdmission(ctx, hook)
			deltas := drainPipeline(t, mf, ctx)
			if !slices.Equal(deltas, []string{"a2"}) {
				t.Fatalf("deltas = %v, want the retried answer", deltas)
			}
			if got := tr.got(); !slices.Equal(got, []string{"attempt a", "attempt a"}) {
				t.Fatalf("attempts = %v, want one identity per invocation", got)
			}
			if !slices.Equal(wraps, []string{"a/", "a/"}) {
				t.Fatalf("hook wraps = %v, want one grant per invocation at the anonymous key", wraps)
			}
		})
	})

	t.Run("cancel after grant surfaces cause", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			acquires, releases, entered := 0, 0, 0
			hook := func(_ types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
				acquires++
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						defer func() { releases++ }()
						for chunk, err := range next(ctx, req) {
							if !yield(chunk, err) {
								return
							}
						}
					}
				}
			}
			a := cappedModel{
				pricedModel: newPricedModel("a", types.Pricing{}, map[string]pricedScript{
					"a/1": func(ctx context.Context, y func(types.ModelChunk, error) bool) {
						entered++
						answer("late", types.Usage{})(ctx, y)
					},
				}),
				profile: types.ModelProfile{Name: "a", MaxInFlight: 1},
			}
			mf, _ := newEndpointChain(t, a, capped("b", nil))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx = chains.WithAttemptTerminal(ctx, stackSpyTerminal(t, &pipelineTrace{}))
			ctx = chains.WithAttemptAdmission(ctx, hook)
			cancel()
			var callErr error
			for _, err := range mf(ctx, types.ModelRequest{}) {
				if err != nil {
					callErr = err
				}
			}
			if !errors.Is(callErr, context.Canceled) {
				t.Fatalf("err = %v, want the context cause", callErr)
			}
			if entered != 0 {
				t.Fatalf("provider entries = %d, want none after the caller cancelled", entered)
			}
			if acquires == 0 || acquires != releases {
				t.Fatalf("hook grants %d releases %d, want every grant released", acquires, releases)
			}
		})
	})

	t.Run("successor reroutes after primary release", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			live, maxLive := 0, 0
			hook := func(_ types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						mu.Lock()
						live++
						if live > maxLive {
							maxLive = live
						}
						mu.Unlock()
						defer func() {
							mu.Lock()
							live--
							mu.Unlock()
						}()
						for chunk, err := range next(ctx, req) {
							if !yield(chunk, err) {
								return
							}
						}
					}
				}
			}
			dep := &types.ModelError{Class: types.ClassDeprecated, Provider: "a"}
			a := cappedModel{
				pricedModel: newPricedModel("a", types.Pricing{}, map[string]pricedScript{"a/1": fail(dep)}),
				profile:     types.ModelProfile{Name: "a", MaxInFlight: 1, Successor: "b"},
			}
			b := capped("b", map[string]pricedScript{"b/1": answer("from-b", types.Usage{})})
			mf, r := newEndpointChain(t, a, b)
			tr := &pipelineTrace{}
			var reroutedTo string
			ctx := chains.WithAttemptTerminal(context.Background(), stackSpyTerminal(t, tr))
			ctx = chains.WithAttemptAdmission(ctx, hook)
			ctx = chains.WithAttemptSuccessor(ctx, func(m types.Model, next types.ModelFunc, _ chains.AttemptSuccessorDecorator) types.ModelFunc {
				return func(sctx context.Context, sreq types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						var last error
						for _, err := range next(sctx, sreq) {
							if err != nil {
								last = err
							}
						}
						var me *types.ModelError
						if !errors.As(last, &me) || me.Class != types.ClassDeprecated || m.Profile().Successor == "" {
							if last != nil {
								yield(types.ModelChunk{}, last)
							}
							return
						}
						name := m.Profile().Successor
						for _, cand := range r.Eligible() {
							if cand.Profile().Name != name {
								continue
							}
							// The wrapper observes the context with the hook
							// still installed, so the reroute enters through
							// its own admission only after the primary
							// released. The successor candidate carries its
							// own endpoint breaker.
							rc := route.WithAttemptBreaker(sctx, r.Breaker(name))
							gate := admissionGate{term: terminalModel{m: cand}}
							reroutedTo = name
							for chunk, err := range gate.Generate(rc, sreq) {
								if !yield(chunk, err) {
									return
								}
							}
							return
						}
						yield(types.ModelChunk{}, last)
					}
				}
			})
			deltas := drainPipeline(t, mf, ctx)
			if !slices.Equal(deltas, []string{"from-b"}) {
				t.Fatalf("deltas = %v, want the rerouted successor answer", deltas)
			}
			if reroutedTo != "b" {
				t.Fatalf("rerouted to %q, want the declared successor b", reroutedTo)
			}
			if got := tr.got(); !slices.Equal(got, []string{"attempt a", "attempt b"}) {
				t.Fatalf("attempts = %v, want the failed primary then the successor", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if maxLive != 1 {
				t.Fatalf("max live slots = %d, want the successor entered only after the primary released", maxLive)
			}
		})
	})
}
