package route

import (
	"context"
	"errors"
	"iter"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
)

func classEndpoints() []*fakeModel {
	return []*fakeModel{
		newFakeModel("batch-a", types.Batch, okStream("batch-a")),
		newFakeModel("fast-a", types.Interactive, okStream("fast-a")),
		newFakeModel("batch-b", types.Batch, okStream("batch-b")),
		newFakeModel("fast-b", types.Interactive, okStream("fast-b")),
		newFakeModel("agentic-a", types.Agentic, okStream("agentic-a")),
	}
}

func assertOrder(t *testing.T, got []types.Model, want []string) {
	t.Helper()
	names := names(got)
	if len(names) != len(want) {
		t.Fatalf("order = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("order = %v, want %v", names, want)
		}
	}
}

func TestRoutingStaticOrder(t *testing.T) {
	t.Run("routing.static-order", func(t *testing.T) {
		endpoints := classEndpoints()
		models := []types.Model{endpoints[0], endpoints[1], endpoints[2], endpoints[3], endpoints[4]}
		r, err := NewRouter(models)
		if err != nil {
			t.Fatal(err)
		}
		assertOrder(t, r.Candidates(), []string{"batch-a", "fast-a", "batch-b", "fast-b", "agentic-a"})
		assertOrder(t, r.Eligible(), []string{"batch-a", "fast-a", "batch-b", "fast-b", "agentic-a"})
		assertOrder(t, models, []string{"batch-a", "fast-a", "batch-b", "fast-b", "agentic-a"})
	})
}

func TestRoutingLatencyClassOrder(t *testing.T) {
	t.Run("routing.latency-class-order", func(t *testing.T) {
		endpoints := classEndpoints()
		models := []types.Model{endpoints[0], endpoints[1], endpoints[2], endpoints[3], endpoints[4]}
		r, err := NewRouter(models, WithLatencyClass(types.Interactive))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"fast-a", "fast-b", "batch-a", "batch-b", "agentic-a"}
		assertOrder(t, r.Candidates(), want)
		assertOrder(t, r.Eligible(), want)
		assertOrder(t, models, []string{"batch-a", "fast-a", "batch-b", "fast-b", "agentic-a"})
	})
}

func TestRoutingLatencyClassNoMatch(t *testing.T) {
	t.Run("routing.latency-class-no-match", func(t *testing.T) {
		models := []types.Model{
			newFakeModel("m1", types.Agentic, okStream("m1")),
			newFakeModel("m2", types.Batch, okStream("m2")),
			newFakeModel("m3", types.Batch, okStream("m3")),
		}
		r, err := NewRouter(models, WithLatencyClass(types.Interactive))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"m1", "m2", "m3"}
		assertOrder(t, r.Candidates(), want)
		assertOrder(t, r.Eligible(), want)
		assertOrder(t, models, want)
	})
}

func TestRoutingLatencyClassBreakerOrder(t *testing.T) {
	t.Run("routing.latency-class-breaker-order", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			endpoints := classEndpoints()
			models := []types.Model{endpoints[0], endpoints[1], endpoints[2], endpoints[3], endpoints[4]}
			r, err := NewRouter(models, WithLatencyClass(types.Interactive))
			if err != nil {
				t.Fatal(err)
			}
			for range defaultOpenThreshold {
				r.RecordFailure("fast-a", transientErr("fast-a"))
			}
			assertOrder(t, r.Candidates(), []string{"fast-b", "batch-a", "batch-b", "agentic-a"})
			assertOrder(t, r.Eligible(), []string{"fast-b", "batch-a", "batch-b", "agentic-a"})

			br := r.Breaker("fast-a")
			br.window, br.halfOpenDelay = 0, 0
			time.Sleep(time.Millisecond)
			if br.State() != HalfOpen {
				t.Fatalf("state = %v, want half-open", br.State())
			}
			if got := r.Eligible(); len(got) != 4 {
				t.Fatalf("eligible = %d, want 4: half-open must not be free admission", len(got))
			}
			if br.probing {
				t.Fatal("Eligible consumed the half-open probe")
			}
			if got := r.Candidates(); len(got) != 5 {
				t.Fatalf("candidates = %d, want 5: a half-open endpoint stays a candidate", len(got))
			}
			if br.probing {
				t.Fatal("reading Candidates consumed the half-open probe")
			}
		})
	})
}

func TestRoutingLatencyClassFallback(t *testing.T) {
	t.Run("routing.latency-class-fallback", func(t *testing.T) {
		preferred1 := newFakeModel("fast-a", types.Interactive,
			[]streamItem{{err: rateLimitedErr("fast-a")}})
		preferred2 := newFakeModel("fast-b", types.Interactive,
			[]streamItem{{err: rateLimitedErr("fast-b")}})
		fallback := newFakeModel("batch-a", types.Batch, okStream("from-batch-a"))
		r, err := NewRouter([]types.Model{preferred1, preferred2, fallback}, WithLatencyClass(types.Interactive))
		if err != nil {
			t.Fatal(err)
		}
		var servedName string
		chunks, err := call(t, r, WithServed(func(m types.Model) { servedName = m.Profile().Name }))
		if err != nil {
			t.Fatal(err)
		}
		if servedName != "batch-a" {
			t.Fatalf("served = %q, want batch-a", servedName)
		}
		if len(chunks) != 1 || chunks[0].Delta != "from-batch-a" {
			t.Fatalf("chunks = %v, want the fallback endpoint's chunk", chunks)
		}
		if preferred1.calls != 1 || preferred2.calls != 1 || fallback.calls != 1 {
			t.Fatalf("calls = %d/%d/%d, want one per endpoint in order", preferred1.calls, preferred2.calls, fallback.calls)
		}
	})
}

// gateChain wraps an endpoint in the attempt gate the endpoint pipeline
// owns: the local admission closure first — the limiter seam's slot — then
// the breaker grant under the pipeline's rules (closed-only for a pinned
// candidate), the provider last, the owned probe settled or released
// exactly once at the exit.
func gateChain(r *Router, admission func(types.Model) error) ChainFunc {
	return func(m types.Model) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				ctx = WithAttemptBreaker(ctx, r.Breaker(m.Profile().Name))
				if admission != nil {
					if err := admission(m); err != nil {
						yield(types.ModelChunk{}, err)
						return
					}
				}
				b, _ := AttemptBreakerFrom(ctx)
				var lease *Lease
				if _, pinned := TargetFrom(ctx); pinned {
					lease, _ = b.AdmitClosed()
				} else {
					lease, _ = b.Admit()
				}
				if lease == nil {
					yield(types.ModelChunk{}, ErrAdmissionDenied)
					return
				}
				cell, _ := ProbeLedgerFrom(ctx)
				settle := func(stopped bool, streamErr error) {
					switch {
					case stopped, callerCanceled(ctx, streamErr), ctx.Err() != nil:
						lease.Release()
					default:
						if lease.Settle(streamErr) && cell != nil {
							cell.SettleProbeOutcome(streamErr)
						}
					}
				}
				for chunk, err := range m.Generate(ctx, req) {
					if err != nil {
						settle(false, err)
						yield(chunk, err)
						return
					}
					if !yield(chunk, nil) {
						settle(true, nil)
						return
					}
				}
				settle(false, nil)
			}
		}
	}
}

// halfOpenBreaker drives name's breaker open with failover-eligible
// failures and fast-forwards it half-open with a free probe.
func halfOpenBreaker(t *testing.T, r *Router, name string) *Breaker {
	t.Helper()
	b := r.Breaker(name)
	for range defaultOpenThreshold {
		r.RecordFailure(name, transientErr(name))
	}
	b.window, b.halfOpenDelay = 0, 0
	time.Sleep(time.Millisecond)
	if b.State() != HalfOpen {
		t.Fatalf("state = %v, want half-open", b.State())
	}
	return b
}

// callChain runs one request through the fallback middleware with a custom
// endpoint chain and drains the stream. The helper chains gate themselves,
// like the endpoint pipeline's chain does.
func callChain(t *testing.T, ctx context.Context, r *Router, chain ChainFunc, opts ...FallbackOption) ([]types.ModelChunk, error) {
	t.Helper()
	opts = append(opts, SelfGatedChain())
	var chunks []types.ModelChunk
	var err error
	for chunk, e := range Fallback(r, chain, opts...)(ctx, types.ModelRequest{}) {
		if e != nil {
			err = e
			break
		}
		chunks = append(chunks, chunk)
	}
	return chunks, err
}

type streamOutcome struct {
	chunks []types.ModelChunk
	err    error
}

// drainStream consumes stream in its own goroutine so the test can cancel
// while the endpoint streams. It stops after stopAfter chunks (0 drains to
// the end) and reports the outcome on done.
func drainStream(stream iter.Seq2[types.ModelChunk, error], stopAfter int, done chan<- streamOutcome) {
	go func() {
		var out streamOutcome
		for chunk, err := range stream {
			if err != nil {
				out.err = err
				break
			}
			out.chunks = append(out.chunks, chunk)
			if stopAfter > 0 && len(out.chunks) >= stopAfter {
				break
			}
		}
		done <- out
	}()
}

// contend releases n concurrent contenders at once and reports how many
// acquired the breaker's probe.
func contend(b *Breaker, n int) int {
	start := make(chan struct{})
	results := make(chan bool, n)
	for range n {
		go func() {
			<-start
			ok, probe := b.AllowProbe()
			results <- ok && probe
		}()
	}
	close(start)
	winners := 0
	for range n {
		if <-results {
			winners++
		}
	}
	return winners
}

// blockingModel streams one chunk, then holds the stream open until the
// context ends and reports its cause: the shape of a stream the caller
// abandons mid-flight.
type blockingModel struct {
	profile types.ModelProfile
	started chan struct{}
	entries int
}

func (m *blockingModel) Profile() types.ModelProfile { return m.profile }

func (m *blockingModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.entries++
		close(m.started)
		if !yield(textChunk("partial").chunk, nil) {
			return
		}
		<-ctx.Done()
		yield(types.ModelChunk{}, context.Cause(ctx))
	}
}

// stalledCleanModel streams one chunk, holds until the context ends, then
// exits without a provider error: the iterator just stops.
type stalledCleanModel struct {
	profile types.ModelProfile
	started chan struct{}
}

func (m *stalledCleanModel) Profile() types.ModelProfile { return m.profile }

func (m *stalledCleanModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		close(m.started)
		if !yield(textChunk("partial").chunk, nil) {
			return
		}
		<-ctx.Done()
	}
}

func TestRoutingProbeEconomy(t *testing.T) {
	t.Run("routing.candidates-preserve-probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			b := newFakeModel("b", types.Interactive, okStream("from-b"))
			r, err := NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			halfOpenBreaker(t, r, "b")

			assertOrder(t, r.Candidates(), []string{"a", "b"})
			if r.Breaker("b").probing {
				t.Fatal("reading Candidates consumed the half-open probe")
			}

			var servedName string
			servedOpt := WithServed(func(m types.Model) { servedName = m.Profile().Name })
			if _, err := callChain(t, context.Background(), r, gateChain(r, nil), servedOpt); err != nil {
				t.Fatal(err)
			}
			if servedName != "a" || b.calls != 0 {
				t.Fatalf("served = %q, b calls = %d, want a serving without touching b", servedName, b.calls)
			}
			if r.Breaker("b").probing {
				t.Fatal("the half-open probe was consumed without an attempt on b")
			}

			// With a fully open, the half-open b is the only candidate; the
			// attempt acquires the probe and its success closes the breaker.
			for range defaultOpenThreshold {
				r.RecordFailure("a", transientErr("a"))
			}
			chunks, err := callChain(t, context.Background(), r, gateChain(r, nil), servedOpt)
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "from-b" {
				t.Fatalf("chunks = %v, want the half-open endpoint's stream", chunks)
			}
			if b.calls != 1 || servedName != "b" {
				t.Fatalf("b calls = %d, served = %q, want the probe serving b", b.calls, servedName)
			}
			if r.Breaker("b").State() != Closed {
				t.Fatalf("state = %v, want the successful probe to close the breaker", r.Breaker("b").State())
			}
		})
	})

	t.Run("routing.denied-candidate-keeps-probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			b := newFakeModel("b", types.Interactive, okStream("from-b"))
			r, err := NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			bb := halfOpenBreaker(t, r, "a")
			failures := bb.failures

			denyA := func(m types.Model) error {
				if m.Profile().Name == "a" {
					return &types.LimitExceededError{Limit: "max_in_flight", Value: 1}
				}
				return nil
			}
			var servedName string
			servedOpt := WithServed(func(m types.Model) { servedName = m.Profile().Name })
			if _, err := callChain(t, context.Background(), r, gateChain(r, denyA), servedOpt); err != nil {
				t.Fatalf("failover past the refusal: %v", err)
			}
			if servedName != "b" || a.calls != 0 {
				t.Fatalf("served = %q, a calls = %d, want the refusal skipped to b without entering a", servedName, a.calls)
			}
			if bb.probing {
				t.Fatal("the denied attempt consumed the half-open probe")
			}
			if bb.failures != failures {
				t.Fatalf("failures = %d, want the refusal to leave the history at %d", bb.failures, failures)
			}

			chunks, err := callChain(t, context.Background(), r, gateChain(r, nil), servedOpt)
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "from-a" || a.calls != 1 {
				t.Fatalf("chunks = %v, a calls = %d, want the later attempt acquiring the probe on a", chunks, a.calls)
			}
			if bb.State() != Closed {
				t.Fatalf("state = %v, want the successful probe to close the breaker", bb.State())
			}
		})
	})

	t.Run("routing.all-candidates-denied-terminal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			b := newFakeModel("b", types.Interactive, okStream("from-b"))
			r, err := NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			aa := halfOpenBreaker(t, r, "a")
			bb := halfOpenBreaker(t, r, "b")
			aFailures, bFailures := aa.failures, bb.failures

			// Two contenders hold both probes; every attempt in the snapshot
			// is refused by its breaker.
			if ok, probe := aa.AllowProbe(); !ok || !probe {
				t.Fatalf("contender on a = (%v, %v), want the probe taken", ok, probe)
			}
			if ok, probe := bb.AllowProbe(); !ok || !probe {
				t.Fatalf("contender on b = (%v, %v), want the probe taken", ok, probe)
			}

			_, err = callChain(t, context.Background(), r, gateChain(r, nil))
			if !errors.Is(err, ErrAdmissionDenied) {
				t.Fatalf("err = %v, want the admission refusal as the terminal result", err)
			}
			if a.calls != 0 || b.calls != 0 {
				t.Fatalf("calls = %d/%d, want no provider entered", a.calls, b.calls)
			}
			if !aa.probing || !bb.probing {
				t.Fatal("a refused attempt must not consume or free another holder's probe")
			}
			if aa.failures != aFailures || bb.failures != bFailures {
				t.Fatal("a refused attempt recorded a failure")
			}
			aa.ReleaseProbe()
			bb.ReleaseProbe()
		})
	})
}

func TestRoutingCancellationPreservesBreaker(t *testing.T) {
	t.Run("routing.cancellation-preserves-breaker", func(t *testing.T) {
		t.Run("caller-cancel", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := &blockingModel{profile: types.ModelProfile{Name: "a", LatencyClass: types.Interactive}, started: make(chan struct{})}
				r, err := NewRouter([]types.Model{m})
				if err != nil {
					t.Fatal(err)
				}
				br := halfOpenBreaker(t, r, "a")
				failures := br.failures

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan streamOutcome, 1)
				drainStream(Fallback(r, gateChain(r, nil), SelfGatedChain())(ctx, types.ModelRequest{}), 0, done)
				<-m.started
				cancel()
				res := <-done
				if res.err == nil || !errors.Is(res.err, context.Canceled) {
					t.Fatalf("err = %v, want the caller's cancellation surfaced", res.err)
				}
				if br.failures != failures {
					t.Fatalf("failures = %d, want the cancelled attempt to leave the history at %d", br.failures, failures)
				}
				if got := contend(br, 4); got != 1 {
					t.Fatalf("contenders that acquired the released probe = %d, want exactly one", got)
				}
				br.ReleaseProbe()
			})
		})

		t.Run("caller-deadline", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := &blockingModel{profile: types.ModelProfile{Name: "a", LatencyClass: types.Interactive}, started: make(chan struct{})}
				r, err := NewRouter([]types.Model{m})
				if err != nil {
					t.Fatal(err)
				}
				br := halfOpenBreaker(t, r, "a")
				failures := br.failures

				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				defer cancel()
				done := make(chan streamOutcome, 1)
				drainStream(Fallback(r, gateChain(r, nil), SelfGatedChain())(ctx, types.ModelRequest{}), 0, done)
				<-m.started
				time.Sleep(time.Second)
				res := <-done
				if res.err == nil || !errors.Is(res.err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want the caller's deadline surfaced", res.err)
				}
				if br.failures != failures {
					t.Fatalf("failures = %d, want the expired deadline to leave the history at %d", br.failures, failures)
				}
				if got := contend(br, 4); got != 1 {
					t.Fatalf("contenders that acquired the released probe = %d, want exactly one", got)
				}
				br.ReleaseProbe()
			})
		})

		t.Run("provider-timeout-counts", func(t *testing.T) {
			timeout := &types.ModelError{Class: types.ClassTransient, Provider: "a", Status: 504}
			m := newFakeModel("a", types.Interactive, []streamItem{{err: timeout}})
			r, err := NewRouter([]types.Model{m})
			if err != nil {
				t.Fatal(err)
			}
			br := r.Breaker("a")
			for range defaultOpenThreshold - 1 {
				r.RecordFailure("a", transientErr("a"))
			}
			failures := br.failures
			if br.State() != Closed {
				t.Fatalf("state = %v, want Closed under the threshold", br.State())
			}

			_, err = callChain(t, context.Background(), r, gateChain(r, nil))
			if !errors.Is(err, timeout) {
				t.Fatalf("err = %v, want the provider timeout surfaced", err)
			}
			if br.failures != failures+1 {
				t.Fatalf("failures = %d, want the provider timeout counted (%d + 1)", br.failures, failures)
			}
			if br.State() != Open {
				t.Fatalf("state = %v, want the threshold reached opening the breaker", br.State())
			}
		})

		t.Run("error-free-end-records-success", func(t *testing.T) {
			m := newFakeModel("a", types.Interactive, okStream("ok"))
			r, err := NewRouter([]types.Model{m})
			if err != nil {
				t.Fatal(err)
			}
			br := r.Breaker("a")
			r.RecordFailure("a", transientErr("a"))
			r.RecordFailure("a", transientErr("a"))

			var servedName string
			chunks, err := callChain(t, context.Background(), r, gateChain(r, nil),
				WithServed(func(m types.Model) { servedName = m.Profile().Name }))
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "ok" || servedName != "a" {
				t.Fatalf("chunks = %v, served = %q, want the healthy stream charged", chunks, servedName)
			}
			if br.failures != 0 {
				t.Fatalf("failures = %d, want the healthy end to reset the history", br.failures)
			}
			if br.State() != Closed {
				t.Fatalf("state = %v, want the breaker closed", br.State())
			}
		})

		t.Run("consumer-stop-records-nothing", func(t *testing.T) {
			m := newFakeModel("a", types.Interactive, []streamItem{textChunk("one"), textChunk("two")})
			r, err := NewRouter([]types.Model{m})
			if err != nil {
				t.Fatal(err)
			}
			br := r.Breaker("a")
			r.RecordFailure("a", transientErr("a"))
			r.RecordFailure("a", transientErr("a"))
			failures := br.failures

			var servedName string
			stream := Fallback(r, gateChain(r, nil),
				WithServed(func(m types.Model) { servedName = m.Profile().Name }),
				SelfGatedChain(),
			)(context.Background(), types.ModelRequest{})
			var got []types.ModelChunk
			for chunk, err := range stream {
				if err != nil {
					t.Fatalf("err = %v, want consumer stop to surface nothing", err)
				}
				got = append(got, chunk)
				break
			}
			if len(got) != 1 || got[0].Delta != "one" {
				t.Fatalf("chunks = %v, want the first chunk only", got)
			}
			if servedName != "a" {
				t.Fatalf("served = %q, want the consumed stream charged", servedName)
			}
			if br.failures != failures {
				t.Fatalf("failures = %d, want consumer stop to leave the history at %d", br.failures, failures)
			}
		})

		t.Run("canceled-error-free-end", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := &stalledCleanModel{profile: types.ModelProfile{Name: "a", LatencyClass: types.Interactive}, started: make(chan struct{})}
				r, err := NewRouter([]types.Model{m})
				if err != nil {
					t.Fatal(err)
				}
				br := r.Breaker("a")
				r.RecordFailure("a", transientErr("a"))
				r.RecordFailure("a", transientErr("a"))
				failures := br.failures

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var served bool
				done := make(chan streamOutcome, 1)
				drainStream(Fallback(r, gateChain(r, nil),
					WithServed(func(types.Model) { served = true }),
					SelfGatedChain(),
				)(ctx, types.ModelRequest{}), 0, done)
				<-m.started
				cancel()
				res := <-done
				if res.err != nil {
					t.Fatalf("err = %v, want a clean iterator exit to surface nothing", res.err)
				}
				if len(res.chunks) != 1 || res.chunks[0].Delta != "partial" {
					t.Fatalf("chunks = %v, want the streamed chunk", res.chunks)
				}
				if !served {
					t.Fatal("the consumed usage was not charged")
				}
				if br.failures != failures {
					t.Fatalf("failures = %d, want the cancelled end to leave the history at %d", br.failures, failures)
				}
			})
		})
	})
}

func TestFallbackPinnedTarget(t *testing.T) {
	a := newFakeModel("a", types.Interactive, okStream("from-a"))
	b := newFakeModel("b", types.Interactive, okStream("from-b"))
	r, err := NewRouter([]types.Model{a, b})
	if err != nil {
		t.Fatal(err)
	}
	var servedName string
	chunks, err := callChain(t, WithTarget(context.Background(), "b"), r, gateChain(r, nil),
		WithServed(func(m types.Model) { servedName = m.Profile().Name }))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 1 || chunks[0].Delta != "from-b" || servedName != "b" {
		t.Fatalf("chunks = %v, served = %q, want the pinned endpoint only", chunks, servedName)
	}
	if a.calls != 0 {
		t.Fatalf("a calls = %d, want the pin to bypass the candidate order", a.calls)
	}

	_, err = callChain(t, WithTarget(context.Background(), "nope"), r, gateChain(r, nil))
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok || me.Code != "unknown_target" {
		t.Fatalf("err = %v, want an unknown_target model error", err)
	}
}

// TestRoutingPlainFallbackGatesProvider pins the witnesses for the
// fallback's own gating of a plain chain: exactly one provider entry per
// half-open probe, the refusal of every contender while the probe is held,
// a failed probe reopening for its window, and a pinned candidate that
// never enters a half-open endpoint.
func TestRoutingPlainFallbackGatesProvider(t *testing.T) {
	t.Run("one-provider-entry-per-probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m := &blockingModel{profile: types.ModelProfile{Name: "a", LatencyClass: types.Interactive}, started: make(chan struct{})}
			r, err := NewRouter([]types.Model{m})
			if err != nil {
				t.Fatal(err)
			}
			br := halfOpenBreaker(t, r, "a")
			failures := br.failures

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan streamOutcome, 1)
			drainStream(Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate })(ctx, types.ModelRequest{}), 0, done)
			<-m.started
			if !br.probing {
				t.Fatal("the plain fallback did not hold the half-open probe while its provider streamed")
			}

			_, contenderErr := call(t, r)
			if !errors.Is(contenderErr, ErrAdmissionDenied) {
				t.Fatalf("contender err = %v, want the admission refusal", contenderErr)
			}
			if m.entries != 1 {
				t.Fatalf("provider entries = %d, want exactly one while the probe is held", m.entries)
			}

			cancel()
			res := <-done
			if res.err == nil || !errors.Is(res.err, context.Canceled) {
				t.Fatalf("err = %v, want the caller's cancellation surfaced", res.err)
			}
			if br.probing {
				t.Fatal("the cancelled attempt kept the probe")
			}
			if br.failures != failures {
				t.Fatalf("failures = %d, want the history preserved at %d", br.failures, failures)
			}
			if got := contend(br, 4); got != 1 {
				t.Fatalf("contenders that acquired the released probe = %d, want exactly one", got)
			}
			br.ReleaseProbe()
		})
	})

	t.Run("failed-probe-reopens-before-another-attempt", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive,
				[]streamItem{{err: transientErr("a")}},
				okStream("recovered"),
			)
			r, err := NewRouter([]types.Model{a})
			if err != nil {
				t.Fatal(err)
			}
			br := r.Breaker("a")
			for range defaultOpenThreshold {
				r.RecordFailure("a", transientErr("a"))
			}
			br.window, br.halfOpenDelay = time.Second, 0
			time.Sleep(time.Second)
			if br.State() != HalfOpen {
				t.Fatalf("state = %v, want half-open", br.State())
			}
			failures := br.failures

			_, err = call(t, r)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok || me.Class != types.ClassTransient || me.Provider != "a" {
				t.Fatalf("err = %v, want the genuine provider failure surfaced", err)
			}
			if br.State() != Open {
				t.Fatalf("state = %v, want the failed probe to reopen the breaker for the window", br.State())
			}
			if br.failures != failures {
				t.Fatalf("failures = %d, want the genuine failure recorded once, at the threshold", br.failures)
			}
			if br.probing {
				t.Fatal("the reopened breaker must not keep the probe held")
			}

			_, err = call(t, r)
			me, ok = errors.AsType[*types.ModelError](err)
			if !ok || me.Code != "all_endpoints_open" {
				t.Fatalf("err = %v, want all endpoints refused while the window runs", err)
			}
			if a.calls != 1 {
				t.Fatalf("a calls = %d, want no provider entry while the breaker is open", a.calls)
			}

			time.Sleep(time.Second)
			chunks, err := call(t, r)
			if err != nil {
				t.Fatalf("probe call: %v", err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "recovered" {
				t.Fatalf("chunks = %v, want the recovered stream", chunks)
			}
			if br.State() != Closed {
				t.Fatalf("state = %v, want the successful probe to close the breaker", br.State())
			}
			if a.calls != 2 {
				t.Fatalf("a calls = %d, want the second probe entering the provider", a.calls)
			}
		})
	})

	t.Run("plain-pin-refuses-half-open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			r, err := NewRouter([]types.Model{a})
			if err != nil {
				t.Fatal(err)
			}
			halfOpenBreaker(t, r, "a")

			var got error
			for _, streamErr := range Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate })(WithTarget(context.Background(), "a"), types.ModelRequest{}) {
				if streamErr != nil {
					got = streamErr
					break
				}
			}
			if !errors.Is(got, ErrAdmissionDenied) {
				t.Fatalf("err = %v, want the pinned half-open endpoint refused", got)
			}
			if a.calls != 0 {
				t.Fatalf("a calls = %d, want no provider entry on a pinned half-open endpoint", a.calls)
			}
		})
	})
}

// TestRoutingProbeOwnership pins the lease ownership rules: a settled
// lease cannot resolve or free anything again, the gate consumes no probe
// while admission is paused, and distinguishable refusals leave probe
// ownership unchanged.
func TestRoutingProbeOwnership(t *testing.T) {
	t.Run("late-outcome-cannot-clear-newer-lease", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := NewBreaker(WithOpenThreshold(2), WithWindow(time.Second), WithHalfOpenDelay(0))
			b.Record(transientErr("a"))
			b.Record(transientErr("a"))
			time.Sleep(time.Second)
			if b.State() != HalfOpen {
				t.Fatalf("state = %v, want half-open", b.State())
			}
			l1, ok := b.Admit()
			if !ok || !l1.Probe() {
				t.Fatalf("first grant = (%v, %v), want the probe", ok, l1.Probe())
			}
			if !l1.Settle(transientErr("a")) {
				t.Fatal("the owned probe must resolve its genuine failure")
			}
			if b.State() != Open {
				t.Fatalf("state = %v, want the failed probe to reopen the breaker", b.State())
			}
			time.Sleep(time.Second)
			l2, ok := b.Admit()
			if !ok || !l2.Probe() {
				t.Fatalf("second grant = (%v, %v), want the newer probe", ok, l2.Probe())
			}
			if l1.Settle(transientErr("a")) {
				t.Fatal("a settled lease must not resolve again")
			}
			l1.Release()
			if !b.probing {
				t.Fatal("the late outcome freed the newer holder's probe")
			}
			if b.failures != 2 {
				t.Fatalf("failures = %d, want the late outcome recorded nowhere", b.failures)
			}
			if !l2.Settle(nil) {
				t.Fatal("the newer lease must resolve its success")
			}
			if b.State() != Closed {
				t.Fatalf("state = %v, want the newer probe's success to close the breaker", b.State())
			}
		})
	})

	t.Run("late-record-cannot-clear-owned-probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := NewBreaker(WithOpenThreshold(2), WithWindow(time.Second), WithHalfOpenDelay(0))
			b.Record(transientErr("a"))
			b.Record(transientErr("a"))
			time.Sleep(time.Second)
			if b.State() != HalfOpen {
				t.Fatalf("state = %v, want half-open", b.State())
			}
			lease, ok := b.Admit()
			if !ok || !lease.Probe() {
				t.Fatalf("grant = (%v, %v), want the owned probe", ok, lease.Probe())
			}
			failureAt := b.openedAt
			stale := func(when string) {
				t.Helper()
				if b.State() != HalfOpen {
					t.Fatalf("%s: state = %v, want the owned probe to keep the breaker half-open", when, b.State())
				}
				if b.failures != 2 {
					t.Fatalf("%s: failures = %d, want the stale outcome recorded nowhere", when, b.failures)
				}
				if !b.openedAt.Equal(failureAt) {
					t.Fatalf("%s: openedAt moved, want the stale outcome to leave the window alone", when)
				}
				if ok, _ := b.AllowProbe(); ok {
					t.Fatalf("%s: a contender was admitted while the owned probe is in flight", when)
				}
			}
			b.Record(transientErr("a"))
			stale("after the late transient failure")
			b.Record(errors.New("genuine failure"))
			stale("after the late genuine failure")
			b.Succeeded()
			stale("after the late success")
			b.ReleaseProbe()
			stale("after the late release")
			lease.Release()
			if b.State() != HalfOpen {
				t.Fatalf("state = %v, want the owner's cancellation to leave the probe free at once", b.State())
			}
			next, ok := b.Admit()
			if !ok || !next.Probe() {
				t.Fatalf("next grant = (%v, %v), want the freed probe re-acquired without waiting", ok, next.Probe())
			}
			if !next.Settle(nil) {
				t.Fatal("the new owner must resolve its success")
			}
			if b.probing || b.failures != 0 || b.State() != Closed {
				t.Fatalf("state = %v probing = %v failures = %d, want the owner's success to close the breaker", b.State(), b.probing, b.failures)
			}
		})
	})

	t.Run("record-and-succeeded-settle-unowned-probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := NewBreaker(WithOpenThreshold(2), WithWindow(time.Second), WithHalfOpenDelay(0))
			b.Record(transientErr("a"))
			b.Record(transientErr("a"))
			time.Sleep(time.Second)
			ok, probe := b.AllowProbe()
			if !ok || !probe {
				t.Fatalf("grant = (%v, %v), want the unowned probe", ok, probe)
			}
			if ok, _ := b.AllowProbe(); ok {
				t.Fatal("a contender was admitted while the unowned probe is in flight")
			}
			b.Record(transientErr("a"))
			if b.probing || b.State() != Open {
				t.Fatalf("state = %v probing = %v, want the failed unowned probe to reopen the breaker", b.State(), b.probing)
			}
			time.Sleep(time.Second)
			ok, probe = b.AllowProbe()
			if !ok || !probe {
				t.Fatalf("grant = (%v, %v), want the reopened probe", ok, probe)
			}
			b.Succeeded()
			if b.probing || b.failures != 0 || b.State() != Closed {
				t.Fatalf("state = %v probing = %v failures = %d, want the unowned success to close the breaker", b.State(), b.probing, b.failures)
			}
		})
	})

	t.Run("gate-probe-waits-for-admission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			r, err := NewRouter([]types.Model{a})
			if err != nil {
				t.Fatal(err)
			}
			br := halfOpenBreaker(t, r, "a")

			entered := make(chan struct{})
			pause := make(chan struct{})
			admission := func(types.Model) error {
				close(entered)
				<-pause
				return nil
			}
			done := make(chan streamOutcome, 1)
			drainStream(Fallback(r, gateChain(r, admission), SelfGatedChain())(context.Background(), types.ModelRequest{}), 0, done)
			<-entered
			if br.probing {
				t.Fatal("the gate consumed the probe before admission was granted")
			}
			if br.State() != HalfOpen {
				t.Fatalf("state = %v, want the probe still available while admission is paused", br.State())
			}
			close(pause)
			res := <-done
			if res.err != nil {
				t.Fatalf("err = %v, want the granted attempt to serve", res.err)
			}
			if br.State() != Closed {
				t.Fatalf("state = %v, want the successful probe to close the breaker", br.State())
			}
		})
	})

	t.Run("distinguishable-refusals-keep-ownership", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, okStream("from-a"))
			b := newFakeModel("b", types.Interactive, okStream("from-b"))
			r, err := NewRouter([]types.Model{a, b})
			if err != nil {
				t.Fatal(err)
			}
			aa := halfOpenBreaker(t, r, "a")
			bb := halfOpenBreaker(t, r, "b")
			aFailures, bFailures := aa.failures, bb.failures

			denials := 0
			denyA := func(m types.Model) error {
				denials++
				if m.Profile().Name == "a" {
					return &types.LimitExceededError{Limit: "max_in_flight", Value: 1}
				}
				return nil
			}
			if ok, probe := bb.AllowProbe(); !ok || !probe {
				t.Fatalf("contender on b = (%v, %v), want the probe taken", ok, probe)
			}
			defer bb.ReleaseProbe()

			_, err = callChain(t, context.Background(), r, gateChain(r, denyA))
			if !errors.Is(err, ErrAdmissionDenied) {
				t.Fatalf("err = %v, want b's breaker refusal as the terminal result", err)
			}
			if _, typed := errors.AsType[*types.LimitExceededError](err); typed {
				t.Fatalf("err = %v, want a's admission refusal replaced by b's", err)
			}
			if denials != 2 {
				t.Fatalf("admission checks = %d, want both candidates evaluated", denials)
			}
			if a.calls != 0 || b.calls != 0 {
				t.Fatalf("calls = %d/%d, want no provider entered", a.calls, b.calls)
			}
			if aa.probing {
				t.Fatal("the refused attempt must not consume a's probe")
			}
			if !bb.probing {
				t.Fatal("the contender must keep b's probe")
			}
			if aa.failures != aFailures || bb.failures != bFailures {
				t.Fatal("the refused attempt recorded a failure")
			}
		})
	})
}

// TestRoutingRefusalSurfacing pins the post-chunk rule and the genuine
// outcome's precedence: a refusal arriving after the first chunk surfaces
// instead of switching endpoints, and a later refusal in an attempt whose
// probe already resolved surfaces the genuine provider failure.
func TestRoutingRefusalSurfacing(t *testing.T) {
	t.Run("refusal-after-chunk-never-switches", func(t *testing.T) {
		limitErr := &types.LimitExceededError{Limit: "max_in_flight", Value: 1}
		a := newFakeModel("a", types.Interactive,
			[]streamItem{textChunk("partial"), {err: limitErr}},
		)
		b := newFakeModel("b", types.Interactive, okStream("from-b"))
		r, err := NewRouter([]types.Model{a, b})
		if err != nil {
			t.Fatal(err)
		}

		chunks, err := call(t, r)
		if len(chunks) != 1 || chunks[0].Delta != "partial" {
			t.Fatalf("chunks = %v, want exactly the first endpoint's chunk", chunks)
		}
		got, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || got != limitErr {
			t.Fatalf("err = %v, want the provider's refusal surfaced as-is", err)
		}
		if b.calls != 0 {
			t.Fatalf("b calls = %d, want a refusal after a chunk to never switch endpoints", b.calls)
		}
	})

	t.Run("genuine-failure-survives-later-refusal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := newFakeModel("a", types.Interactive, []streamItem{{err: transientErr("a")}})
			r, err := NewRouter([]types.Model{a})
			if err != nil {
				t.Fatal(err)
			}
			br := r.Breaker("a")
			for range defaultOpenThreshold {
				r.RecordFailure("a", transientErr("a"))
			}
			br.window, br.halfOpenDelay = time.Second, 0
			time.Sleep(time.Second)
			if br.State() != HalfOpen {
				t.Fatalf("state = %v, want half-open", br.State())
			}
			failures := br.failures

			// The gate-shaped chain retries: the first invocation's genuine
			// transient failure settles the probe and reopens the breaker,
			// the retried invocation is refused by it. The refusal must not
			// mask the genuine failure.
			chain := func(m types.Model) types.ModelFunc {
				return retry.Exponential()(gateChain(r, nil)(m))
			}
			_, err = callChain(t, context.Background(), r, chain)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok || me.Class != types.ClassTransient || me.Provider != "a" {
				t.Fatalf("err = %v, want the genuine provider failure, not the later refusal", err)
			}
			if br.State() != Open {
				t.Fatalf("state = %v, want the failed probe's reopen to hold", br.State())
			}
			if br.failures != failures {
				t.Fatalf("failures = %d, want the settled outcome recorded exactly once", br.failures)
			}
			if a.calls != 1 {
				t.Fatalf("a calls = %d, want the refused retry to never enter the provider", a.calls)
			}
		})
	})
}
