package hedge_test

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/route"
)

type pipeModel struct {
	prof types.ModelProfile
	gen  func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool
}

func (m *pipeModel) Profile() types.ModelProfile { return m.prof }

func (m *pipeModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) { m.gen(ctx, yield) }
}

func pipeProfile(name string) types.ModelProfile {
	return types.ModelProfile{Name: name, Caps: types.Caps{Streaming: true}, MaxInFlight: 1}
}

func pipeRunCtx(id string) context.Context {
	return types.WithRunInfo(context.Background(), types.RunInfo{RunID: id})
}

func collectPipe(seq iter.Seq2[types.ModelChunk, error]) ([]types.ModelChunk, error) {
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

// slotCount counts the admission closures a test chain hands out, so a
// witness can prove each attempt acquires its own slot and releases it
// before the call returns.
type slotCount struct {
	mu                 sync.Mutex
	acquired, released int
	onAcquire          func(n int)
}

func (c *slotCount) admission() limit.Admission {
	return func(context.Context) (func(), error) {
		c.mu.Lock()
		c.acquired++
		n, hook := c.acquired, c.onAcquire
		c.mu.Unlock()
		if hook != nil {
			hook(n)
		}
		return func() {
			c.mu.Lock()
			c.released++
			c.mu.Unlock()
		}, nil
	}
}

func (c *slotCount) counts() (acquired, released int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.acquired, c.released
}

// pipelineChain builds the endpoint chain the pipeline witness drives: it
// installs the per-endpoint admission and breaker through the context seams
// and consumes them gate-style, one slot and one probe per provider
// invocation, with the run context's terminal builder as the terminal of
// last resort.
func pipelineChain(r *route.Router, reg *limit.Registry, slots *slotCount) route.ChainFunc {
	return func(m types.Model) types.ModelFunc {
		name := m.Profile().Name
		br := r.Breaker(name)
		base, baseErr := reg.AdmissionFor(m.Profile(), "")
		var adm limit.Admission
		if baseErr == nil && base != nil {
			adm = func(ctx context.Context) (func(), error) {
				release, err := base(ctx)
				if err != nil {
					return nil, err
				}
				slots.mu.Lock()
				slots.acquired++
				slots.mu.Unlock()
				return func() {
					release()
					slots.mu.Lock()
					slots.released++
					slots.mu.Unlock()
				}, nil
			}
		}
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if baseErr != nil {
					yield(types.ModelChunk{}, baseErr)
					return
				}
				if adm != nil {
					ctx = limit.WithAdmission(ctx, adm)
				}
				ctx = route.WithAttemptBreaker(ctx, br)
				if a, ok := limit.AdmissionFrom(ctx); ok {
					release, err := a(ctx)
					if err != nil {
						yield(types.ModelChunk{}, err)
						return
					}
					defer release()
				}
				if b, ok := route.AttemptBreakerFrom(ctx); ok {
					granted, probe := b.AllowProbe()
					if !granted {
						yield(types.ModelChunk{}, route.ErrAdmissionDenied)
						return
					}
					if probe {
						defer b.ReleaseProbe()
					}
				}
				gen := m.Generate
				if build, ok := chains.AttemptTerminalFrom(ctx); ok {
					gen = build(m)
				}
				for c, e := range gen(ctx, req) {
					if !yield(c, e) {
						return
					}
				}
			}
		}
	}
}

// gateNext dispatches every call to its named endpoint, honouring the pin a
// hedge secondary carries, behind one counting admission per invocation.
func gateNext(byName map[string]types.Model, slots *slotCount) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			name := "a"
			if pinned, ok := route.TargetFrom(ctx); ok {
				name = pinned
			}
			release, err := slots.admission()(ctx)
			if err != nil {
				yield(types.ModelChunk{}, err)
				return
			}
			defer release()
			for c, e := range byName[name].Generate(ctx, req) {
				if !yield(c, e) {
					return
				}
			}
		}
	}
}

// The hedge's secondary attempt enters the same endpoint pipeline as the
// primary: it acquires its own admission slot, consumes its own probe and
// reaches the terminal builder, and its outcome feeds the endpoint breaker.
func TestHedgeSecondaryPipeline(t *testing.T) {
	t.Run("chains.hedge-secondary-pipeline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				mu    sync.Mutex
				doneA bool
			)
			a := &pipeModel{prof: pipeProfile("a"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				mu.Lock()
				doneA = true
				mu.Unlock()
				return true
			}}
			b := &pipeModel{prof: pipeProfile("b"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-ok"}, nil)
			}}
			r, err := route.NewRouter([]types.Model{a, b},
				route.WithBreaker("b", route.NewBreaker(route.WithOpenThreshold(2))))
			if err != nil {
				t.Fatal(err)
			}
			// One recorded failure keeps b closed but counts: the
			// secondary's success must reset it, which a further failure
			// then proves.
			r.Breaker("b").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "b"})
			reg := limit.NewRegistry()
			slots := &slotCount{}
			var identities []string
			next := route.Fallback(r, pipelineChain(r, reg, slots), route.SelfGatedChain())
			mw := hedge.New(hedge.HedgePolicy{After: 20 * time.Millisecond, Targets: r.Eligible})
			ctx := chains.WithAttemptTerminal(pipeRunCtx("r1"), func(m types.Model) types.ModelFunc {
				mu.Lock()
				identities = append(identities, m.Profile().Name)
				mu.Unlock()
				return m.Generate
			})
			chunks, callErr := collectPipe(mw(next)(ctx, types.ModelRequest{}))
			if callErr != nil {
				t.Fatalf("err = %v", callErr)
			}
			if len(chunks) == 0 || chunks[0].Delta != "b-ok" {
				t.Fatalf("chunks = %v, want the secondary's answer", chunks)
			}
			mu.Lock()
			ids := append([]string(nil), identities...)
			loserDone := doneA
			mu.Unlock()
			if len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
				t.Fatalf("terminal identities = %v, want both pumps' a and b", ids)
			}
			if !loserDone {
				t.Fatal("the loser's pump had not completed when the call returned")
			}
			if acquired, released := slots.counts(); acquired != 2 || released != 2 {
				t.Fatalf("slots = %d/%d, want one acquired and released slot per attempt", acquired, released)
			}
			// The secondary's outcome fed its breaker: the winner's success
			// reset the recorded failure, so one more failure stays closed.
			r.Breaker("b").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "b"})
			if state := r.Breaker("b").State(); state != route.Closed {
				t.Fatalf("b breaker = %v, want closed after the secondary's recorded success", state)
			}
			if state := r.Breaker("a").State(); state != route.Closed {
				t.Fatalf("a breaker = %v, want closed: the cancelled loser records nothing", state)
			}
		})
	})
}

// The fire-time target read is live: the endpoint the fallback retargeted
// the primary to is never hedged again, while a genuine spare still hedges.
func TestHedgeLiveRetarget(t *testing.T) {
	fakeFallback := func(byName map[string]types.Model, pins *[]string, mu *sync.Mutex) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				name := "b"
				if pinned, ok := route.TargetFrom(ctx); ok {
					name = pinned
					mu.Lock()
					*pins = append(*pins, pinned)
					mu.Unlock()
				}
				if att, ok := chains.AttemptFrom(ctx); ok {
					att.Serve(byName[name].Profile())
				}
				for c, e := range byName[name].Generate(ctx, req) {
					if !yield(c, e) {
						return
					}
				}
			}
		}
	}
	t.Run("chains.hedge-skips-live-primary-endpoint", func(t *testing.T) {
		t.Run("live-only-b-leaves-primary-alone", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := &pipeModel{prof: pipeProfile("a"), gen: func(context.Context, func(types.ModelChunk, error) bool) bool {
					return true
				}}
				b := &pipeModel{prof: pipeProfile("b"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
					time.Sleep(30 * time.Millisecond)
					return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-ok"}, nil)
				}}
				reads := 0
				targets := func() []types.Model {
					reads++
					if reads == 1 {
						return []types.Model{a, b}
					}
					return []types.Model{b}
				}
				var (
					mu   sync.Mutex
					pins []string
				)
				next := fakeFallback(map[string]types.Model{"a": a, "b": b}, &pins, &mu)
				mw := hedge.New(hedge.HedgePolicy{After: 20 * time.Millisecond, Targets: targets, Budget: 1})
				sink := &hedge.Sink{}
				chunks, err := collectPipe(mw(next)(hedge.WithSink(pipeRunCtx("r1"), sink), types.ModelRequest{}))
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "b-ok" {
					t.Fatalf("chunks = %v, want the retargeted primary's answer", chunks)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(pins) != 0 {
					t.Fatalf("pins = %v, want none: the live primary b leaves no spare to hedge", pins)
				}
				if attempts, endpoint := sink.Outcome(); attempts != 1 || endpoint != "b" {
					t.Fatalf("sink = %d/%q, want 1/b: no secondary started", attempts, endpoint)
				}
			})
		})
		t.Run("spare-a-legitimately-hedges", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := &pipeModel{prof: pipeProfile("a"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
					return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a-ok"}, nil)
				}}
				b := &pipeModel{prof: pipeProfile("b"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
					time.Sleep(30 * time.Millisecond)
					return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-ok"}, nil)
				}}
				var (
					mu   sync.Mutex
					pins []string
				)
				next := fakeFallback(map[string]types.Model{"a": a, "b": b}, &pins, &mu)
				mw := hedge.New(hedge.HedgePolicy{
					After:   20 * time.Millisecond,
					Targets: func() []types.Model { return []types.Model{a, b} },
					Budget:  1,
				})
				sink := &hedge.Sink{}
				chunks, err := collectPipe(mw(next)(hedge.WithSink(pipeRunCtx("r1"), sink), types.ModelRequest{}))
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "a-ok" {
					t.Fatalf("chunks = %v, want the spare's answer", chunks)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(pins) != 1 || pins[0] != "a" {
					t.Fatalf("pins = %v, want the spare a pinned once", pins)
				}
				if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "a" {
					t.Fatalf("sink = %d/%q, want 2/a", attempts, endpoint)
				}
			})
		})
	})
}

// A cancelled hedged call surfaces the caller's context cause, completes
// both pumps and releases both admission slots before returning, and never
// emits past a consumer stop.
func TestHedgeCancelledCalls(t *testing.T) {
	openStream := func(afterBody func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool) *pipeModel {
		return &pipeModel{prof: pipeProfile("a"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
			yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &types.Usage{InputTokens: 1}}, nil)
			time.Sleep(30 * time.Millisecond)
			if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a"}, nil) {
				return false
			}
			if afterBody == nil {
				<-ctx.Done()
				return true
			}
			afterBody(ctx, yield)
			return true
		}}
	}
	blocked := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
		<-ctx.Done()
		return true
	}}
	hedged := func(a, b *pipeModel, slots *slotCount) (context.Context, context.CancelCauseFunc, types.ModelFunc) {
		byName := map[string]types.Model{"a": a, "b": b}
		mw := hedge.New(hedge.HedgePolicy{
			After:   20 * time.Millisecond,
			Targets: func() []types.Model { return []types.Model{a, b} },
			Budget:  1,
		})
		ctx, cancel := context.WithCancelCause(pipeRunCtx("r1"))
		return ctx, cancel, mw(gateNext(byName, slots))
	}

	t.Run("chains.hedge-cancel-surfaces-error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &pipeModel{prof: pipeProfile("a"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				return true
			}}
			var (
				mu           sync.Mutex
				doneA, doneB bool
				slots        slotCount
				once         sync.Once
				bothHeld     = make(chan struct{})
			)
			a.gen = func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				mu.Lock()
				doneA = true
				mu.Unlock()
				return true
			}
			bGen := blocked.gen
			b := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				bGen(ctx, yield)
				mu.Lock()
				doneB = true
				mu.Unlock()
				return true
			}}
			slots.onAcquire = func(n int) {
				if n == 2 {
					once.Do(func() { close(bothHeld) })
				}
			}
			ctx, cancel, call := hedged(a, b, &slots)
			cause := errors.New("caller gave up")
			go func() {
				<-bothHeld
				cancel(cause)
			}()
			chunks, err := collectPipe(call(ctx, types.ModelRequest{}))
			if !errors.Is(err, cause) {
				t.Fatalf("err = %v, want the caller's cancel cause", err)
			}
			if len(chunks) != 0 {
				t.Fatalf("chunks = %v, want none before the body", chunks)
			}
			mu.Lock()
			defer mu.Unlock()
			if !doneA || !doneB {
				t.Fatalf("pumps done a=%v b=%v, want both completed before the call returned", doneA, doneB)
			}
			if acquired, released := slots.counts(); acquired != 2 || released != 2 {
				t.Fatalf("slots = %d/%d, want both admission slots released", acquired, released)
			}
		})
	})

	t.Run("chains.hedge-cancel-after-selection", func(t *testing.T) {
		t.Run("clean-winner-close", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var (
					mu    sync.Mutex
					doneB bool
					slots slotCount
				)
				b := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					<-ctx.Done()
					mu.Lock()
					doneB = true
					mu.Unlock()
					return true
				}}
				a := openStream(nil) // closes cleanly once cancelled
				ctx, cancel, call := hedged(a, b, &slots)
				cause := errors.New("caller gave up")
				bodySeen := make(chan struct{})
				go func() {
					<-bodySeen
					cancel(cause)
				}()
				markBody := sync.OnceFunc(func() { close(bodySeen) })
				var (
					chunks int
					err    error
					first  = true
				)
				call(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
					if e != nil {
						err = e
						return false
					}
					chunks++
					if first {
						first = false
						return true
					}
					markBody()
					return true
				})
				if !errors.Is(err, cause) {
					t.Fatalf("err = %v, want the caller's cancel cause", err)
				}
				if chunks != 2 {
					t.Fatalf("chunks = %d, want the usage chunk and the winner's body", chunks)
				}
				mu.Lock()
				defer mu.Unlock()
				if !doneB {
					t.Fatal("the loser's pump had not completed when the call returned")
				}
				if acquired, released := slots.counts(); acquired != 2 || released != 2 {
					t.Fatalf("slots = %d/%d, want both admission slots released", acquired, released)
				}
			})
		})
		t.Run("winner-yields-context-err", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				slots := slotCount{}
				b := blocked
				a := openStream(func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					<-ctx.Done()
					yield(types.ModelChunk{}, ctx.Err())
					return true
				})
				ctx, cancel, call := hedged(a, b, &slots)
				cause := errors.New("caller gave up")
				bodySeen := make(chan struct{})
				go func() {
					<-bodySeen
					cancel(cause)
				}()
				markBody := sync.OnceFunc(func() { close(bodySeen) })
				var (
					chunks int
					err    error
					first  = true
				)
				call(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
					if e != nil {
						err = e
						return false
					}
					chunks++
					if first {
						first = false
						return true
					}
					markBody()
					return true
				})
				if !errors.Is(err, cause) {
					t.Fatalf("err = %v, want the caller's cancel cause even when the winner pump reports ctx.Err", err)
				}
				if chunks != 2 {
					t.Fatalf("chunks = %d, want the usage chunk and the winner's body", chunks)
				}
				if acquired, released := slots.counts(); acquired != 2 || released != 2 {
					t.Fatalf("slots = %d/%d, want both admission slots released", acquired, released)
				}
			})
		})
		t.Run("buffered provider error yields the caller cause", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var (
					mu    sync.Mutex
					doneB bool
					slots slotCount
				)
				bGen := blocked.gen
				b := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					bGen(ctx, yield)
					mu.Lock()
					doneB = true
					mu.Unlock()
					return true
				}}
				enqueueOrder := make(chan struct{})
				a := &pipeModel{prof: pipeProfile("a"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					yield(types.ModelChunk{Kind: types.DeltaReasoning, Usage: &types.Usage{InputTokens: 1}}, nil)
					time.Sleep(30 * time.Millisecond)
					yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a-body"}, nil)
					<-enqueueOrder
					yield(types.ModelChunk{}, errors.New("buffered provider failure"))
					return true
				}}
				ctx, cancel, call := hedged(a, b, &slots)
				cause := errors.New("caller gave up")
				var (
					chunks int
					err    error
					first  = true
				)
				call(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
					if e != nil {
						err = e
						return false
					}
					chunks++
					if first {
						first = false
						return true
					}
					close(enqueueOrder)
					cancel(cause)
					return true
				})
				if !errors.Is(err, cause) {
					t.Fatalf("err = %v, want the caller's cancel cause, not the buffered provider error", err)
				}
				if chunks != 2 {
					t.Fatalf("chunks = %d, want the usage chunk and the winner's body", chunks)
				}
				mu.Lock()
				defer mu.Unlock()
				if !doneB {
					t.Fatal("the loser's pump had not completed when the call returned")
				}
				if acquired, released := slots.counts(); acquired != 2 || released != 2 {
					t.Fatalf("slots = %d/%d, want both admission slots released", acquired, released)
				}
			})
		})
		t.Run("consumer-stop-keeps-silent", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var (
					mu    sync.Mutex
					doneB bool
					slots slotCount
				)
				b := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					<-ctx.Done()
					mu.Lock()
					doneB = true
					mu.Unlock()
					return true
				}}
				a := openStream(nil)
				_, _, call := hedged(a, b, &slots)
				var (
					chunks int
					err    error
				)
				call(pipeRunCtx("r1"), types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
					if e != nil {
						err = e
						return false
					}
					chunks++
					return false
				})
				if err != nil {
					t.Fatalf("err = %v, want no error after a consumer stop", err)
				}
				if chunks != 1 {
					t.Fatalf("chunks = %d, want the single yielded chunk", chunks)
				}
				mu.Lock()
				defer mu.Unlock()
				if !doneB {
					t.Fatal("the loser's pump had not completed when the call returned")
				}
				if acquired, released := slots.counts(); acquired != 2 || released != 2 {
					t.Fatalf("slots = %d/%d, want both admission slots released", acquired, released)
				}
			})
		})
	})
}

// The two branches of one hedged call exclude each other on a live
// same-endpoint claim: the losing side is refused while the claim is
// held, the released endpoint accepts the other side again, and a call
// outside a hedge coordination context always claims without a release.
func TestHedgeBranchClaims(t *testing.T) {
	t.Run("opposing claims exclude and reacquire", func(t *testing.T) {
		primary, secondary := route.HedgeBranches(context.Background())
		releasePrimary, ok := route.ClaimHedgeEndpoint(primary, "b")
		if !ok || releasePrimary == nil {
			t.Fatalf("primary claim ok=%t release nil=%t, want granted with a release", ok, releasePrimary == nil)
		}
		if dup, ok := route.ClaimHedgeEndpoint(primary, "b"); ok || dup != nil {
			t.Fatalf("duplicate same-branch claim ok=%t release nil=%t, want refused with no release", ok, dup == nil)
		}
		// Ordered barrier: the secondary's attempt is evaluated while the
		// primary's claim is live, and this goroutine proceeds only after
		// its verdict arrives.
		refused := make(chan bool)
		go func() {
			_, ok := route.ClaimHedgeEndpoint(secondary, "b")
			refused <- ok
		}()
		if ok := <-refused; ok {
			t.Fatal("the secondary claimed b while the primary held the live claim")
		}
		releasePrimary()
		releasePrimary()
		releaseSecondary, ok := route.ClaimHedgeEndpoint(secondary, "b")
		if !ok || releaseSecondary == nil {
			t.Fatalf("secondary reacquisition ok=%v, want granted after the release", ok)
		}
		releaseSecondary()
		release, ok := route.ClaimHedgeEndpoint(context.Background(), "b")
		if !ok || release != nil {
			t.Fatalf("uncoordinated claim ok=%t release nil=%t, want nil and true", ok, release == nil)
		}
	})
}

// A branch that loses the endpoint claim skips the contested endpoint
// without recording a failure, and the claimant stays eligible to win:
// the primary claims b by failover before the timer fires, the
// secondary's pinned b attempt is refused at the claim, and the primary's
// b answer wins without the refusal surfacing.
func TestHedgeClaimSkipsContestedEndpoint(t *testing.T) {
	t.Run("primary claim beats the hedge fire", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				mu       sync.Mutex
				enteredB int
			)
			a := &pipeModel{prof: pipeProfile("a"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				return yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassRateLimited, Provider: "a"})
			}}
			b := &pipeModel{prof: pipeProfile("b"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				mu.Lock()
				enteredB++
				mu.Unlock()
				time.Sleep(30 * time.Millisecond)
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-ok"}, nil)
			}}
			r, err := route.NewRouter([]types.Model{a, b},
				route.WithBreaker("b", route.NewBreaker(route.WithOpenThreshold(1))))
			if err != nil {
				t.Fatal(err)
			}
			next := route.Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate })
			mw := hedge.New(hedge.HedgePolicy{After: 20 * time.Millisecond, Targets: r.Eligible})
			sink := &hedge.Sink{}
			chunks, callErr := collectPipe(mw(next)(hedge.WithSink(pipeRunCtx("r1"), sink), types.ModelRequest{}))
			if callErr != nil {
				t.Fatalf("err = %v, want the claim refusal to stay internal", callErr)
			}
			if len(chunks) != 1 || chunks[0].Delta != "b-ok" {
				t.Fatalf("chunks = %v, want the primary's b answer", chunks)
			}
			mu.Lock()
			entries := enteredB
			mu.Unlock()
			if entries != 1 {
				t.Fatalf("b entries = %d, want only the claimant's entry", entries)
			}
			if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "b" {
				t.Fatalf("sink = %d/%q, want 2/b with the primary as winner", attempts, endpoint)
			}
			if state := r.Breaker("b").State(); state != route.Closed {
				t.Fatalf("b breaker = %v, want closed after the claimant's success", state)
			}
		})
	})
}

// A secondary that fails over to a different actual endpoint before its
// first body reports and wins under the actual endpoint's identity: the
// outer attempt record and the sink name carry the actually served
// profile, not the pinned target the secondary fired with.
func TestHedgeSecondaryServedProfile(t *testing.T) {
	t.Run("secondary winner reports the actual served endpoint", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &pipeModel{prof: pipeProfile("a"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				return true
			}}
			b := &pipeModel{prof: pipeProfile("b"), gen: func(context.Context, func(types.ModelChunk, error) bool) bool {
				return true
			}}
			c := &pipeModel{prof: pipeProfile("c"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				time.Sleep(5 * time.Millisecond)
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "c-ok"}, nil)
			}}
			byName := map[string]types.Model{"a": a, "b": b, "c": c}
			next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					served := "a"
					if _, ok := route.TargetFrom(ctx); ok {
						// The pinned b attempt fails over to its
						// successor c before the first body.
						served = "c"
					}
					if att, ok := chains.AttemptFrom(ctx); ok {
						att.Serve(byName[served].Profile())
					}
					for m, e := range byName[served].Generate(ctx, req) {
						if !yield(m, e) {
							return
						}
					}
				}
			}
			mw := hedge.New(hedge.HedgePolicy{
				After:   20 * time.Millisecond,
				Targets: func() []types.Model { return []types.Model{a, b} },
				Budget:  1,
			})
			outer := chains.NewAttempt()
			sink := &hedge.Sink{}
			ctx := chains.WithAttempt(hedge.WithSink(pipeRunCtx("r1"), sink), outer)
			chunks, callErr := collectPipe(mw(next)(ctx, types.ModelRequest{}))
			if callErr != nil {
				t.Fatalf("err = %v", callErr)
			}
			if len(chunks) != 1 || chunks[0].Delta != "c-ok" {
				t.Fatalf("chunks = %v, want the successor c's answer", chunks)
			}
			if prof, ok := outer.Served(); !ok || prof.Name != "c" {
				t.Fatalf("outer served = %q ok=%t, want the actual endpoint c", prof.Name, ok)
			}
			if attempts, endpoint := sink.Outcome(); attempts != 2 || endpoint != "c" {
				t.Fatalf("sink = %d/%q, want 2/c naming the actual endpoint", attempts, endpoint)
			}
		})
	})
}

// A caller that cancels while its held header item is being forwarded gets
// the caller's cause as the only terminal result: no further held item is
// forwarded, and a secondary terminal error stays internal.
func TestHedgeCancelledHeaders(t *testing.T) {
	t.Run("cancel on first held header forwards only the cause", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &pipeModel{prof: pipeProfile("a"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "h1"}, nil)
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "h2"}, nil)
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "body"}, nil)
			}}
			b := &pipeModel{prof: pipeProfile("b"), gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				return true
			}}
			mw := hedge.New(hedge.HedgePolicy{
				After:   20 * time.Millisecond,
				Targets: func() []types.Model { return []types.Model{a, b} },
				Budget:  1,
			})
			ctx, cancel := context.WithCancelCause(pipeRunCtx("r1"))
			cause := errors.New("caller gave up on the header")
			var (
				chunks int
				err    error
			)
			mw(a.Generate)(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
				if e != nil {
					err = e
					return false
				}
				chunks++
				cancel(cause)
				return true
			})
			if !errors.Is(err, cause) {
				t.Fatalf("err = %v, want the caller's cancel cause as the only terminal", err)
			}
			if chunks != 1 {
				t.Fatalf("chunks = %d, want only the header the cancel landed on", chunks)
			}
		})
	})
	t.Run("cancelled header keeps the secondary terminal silent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &pipeModel{prof: pipeProfile("a"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "h1"}, nil)
				time.Sleep(30 * time.Millisecond)
				return true
			}}
			b := &pipeModel{prof: pipeProfile("b"), gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				return yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassRateLimited, Provider: "b"})
			}}
			mw := hedge.New(hedge.HedgePolicy{
				After:   20 * time.Millisecond,
				Targets: func() []types.Model { return []types.Model{a, b} },
				Budget:  1,
			})
			ctx, cancel := context.WithCancelCause(pipeRunCtx("r1"))
			cause := errors.New("caller gave up on the header")
			var (
				chunks int
				err    error
			)
			mw(a.Generate)(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
				if e != nil {
					err = e
					return false
				}
				chunks++
				cancel(cause)
				return true
			})
			if !errors.Is(err, cause) {
				t.Fatalf("err = %v, want the caller's cancel cause, not the secondary error", err)
			}
			if chunks != 1 {
				t.Fatalf("chunks = %d, want only the header the cancel landed on", chunks)
			}
		})
	})
}
