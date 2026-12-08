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
	"github.com/victorzhuk/gohan/std/retry"
	"github.com/victorzhuk/gohan/std/route"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// readmissionTrace records the provider invocations the pipeline makes in
// order, with the live-holder count at each entry.
type readmissionTrace struct {
	mu     sync.Mutex
	events []string
	live   int
	max    int
}

func (tr *readmissionTrace) enter(name string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.events = append(tr.events, "enter "+name)
	tr.live++
	if tr.live > tr.max {
		tr.max = tr.live
	}
}

func (tr *readmissionTrace) exit(name string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.events = append(tr.events, "exit "+name)
	tr.live--
}

func (tr *readmissionTrace) snapshot() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.events...)
}

func (tr *readmissionTrace) overlaps() bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.max > 1
}

// readmissionSink observes the occupancy gauge and the admission
// acquisitions the production registry reports through the run telemetry.
type readmissionSink struct {
	mu     sync.Mutex
	gauges []float64
	waits  int
}

func (s *readmissionSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *readmissionSink) Count(context.Context, string, int64, ...types.Attr) {}

func (s *readmissionSink) Record(_ context.Context, name string, _ float64, _ ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == telemetry.MetricModelQueueWait {
		s.waits++
	}
}

func (s *readmissionSink) Gauge(_ context.Context, _ string, v float64, _ ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gauges = append(s.gauges, v)
}

func (s *readmissionSink) snapshot() ([]float64, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]float64(nil), s.gauges...), s.waits
}

func readmissionTelemetry(t *testing.T, sink *readmissionSink, ctx context.Context) context.Context {
	t.Helper()
	m, err := telemetry.Build(sink, telemetry.DefaultMetrics)
	if err != nil {
		t.Fatalf("telemetry build: %v", err)
	}
	return types.WithTelemetry(ctx, m)
}

// readmissionTerminal witnesses every provider invocation: the gate runs
// it after the admission slot is held, so each enter/exit pair bounds one
// live holder.
func readmissionTerminal(tr *readmissionTrace) chains.AttemptTerminalBuilder {
	return func(m types.Model) types.ModelFunc {
		name := m.Profile().Name
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				tr.enter(name)
				defer tr.exit(name)
				for chunk, err := range m.Generate(ctx, req) {
					if !yield(chunk, err) {
						return
					}
				}
			}
		}
	}
}

// readmissionResult carries one call's text deltas and terminal error.
type readmissionResult struct {
	deltas []string
	err    error
}

// drainReadmission consumes one call on its own goroutine.
func drainReadmission(mf types.ModelFunc, ctx context.Context) <-chan readmissionResult {
	done := make(chan readmissionResult, 1)
	go func() {
		var res readmissionResult
		for chunk, err := range mf(ctx, types.ModelRequest{}) {
			if err != nil {
				res.err = err
				break
			}
			if chunk.Kind == types.DeltaText {
				res.deltas = append(res.deltas, chunk.Delta)
			}
		}
		done <- res
	}()
	return done
}

// readmissionOutcome is the fixture's recorded evidence.
type readmissionOutcome struct {
	events          []string
	starts          int
	settled         int
	overlap         bool
	gauges          []float64
	queueWaits      int
	retryDeltas     []string
	retryErr        error
	contenderDeltas []string
	contenderErr    error
}

// runEndpointReadmission drives one cap-one endpoint through the assembled
// default chain on the fake clock. The first provider entry fails before
// any chunk, so the default retry parks on its backoff. While it sleeps, a
// second call to the same chain and key takes the slot and holds it past
// the scheduled retry wake. The contender releases, the retry re-enters,
// and both calls settle.
func runEndpointReadmission(t *testing.T) readmissionOutcome {
	t.Helper()
	var out readmissionOutcome
	synctest.Test(t, func(t *testing.T) {
		transient := &types.ModelError{Class: types.ClassTransient, Provider: "a"}

		entered := make(chan string, 4)
		hold := make(chan struct{})

		a := cappedModel{
			pricedModel: newPricedModel("a", types.Pricing{}, map[string]pricedScript{
				"a/1": func(ctx context.Context, y func(types.ModelChunk, error) bool) {
					entered <- "a/1"
					fail(transient)(ctx, y)
				},
				"a/2": func(ctx context.Context, y func(types.ModelChunk, error) bool) {
					entered <- "a/2"
					<-hold
					answer("contender", types.Usage{})(ctx, y)
				},
				"a/3": answer("readmitted", types.Usage{}),
			}),
			profile: types.ModelProfile{Name: "a", MaxInFlight: 1},
		}

		r, err := route.NewRouter([]types.Model{a})
		if err != nil {
			t.Fatal(err)
		}
		mf := composeModelChain(
			ModelChain(r, WithHedgePolicy(hedge.HedgePolicy{Disabled: true})),
			func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{}, errors.New("composed terminal reached outside the endpoint pipeline"))
				}
			},
		)

		trace := &readmissionTrace{}
		sink := &readmissionSink{}
		ctx := chains.WithAttemptTerminal(
			readmissionTelemetry(t, sink, context.Background()),
			readmissionTerminal(trace),
		)

		doneA := drainReadmission(mf, ctx)
		if got := <-entered; got != "a/1" {
			t.Fatalf("first provider entry = %q, want a/1", got)
		}
		// Wait returns once the retry sleeps; the pending backoff timer
		// stays unfired while no goroutine advances the bubble.
		synctest.Wait()
		if got := a.calls(); got != 1 {
			t.Fatalf("provider starts after the first entry = %d, want 1", got)
		}
		if !a.returnedKey("a/1") {
			t.Fatal("the failed attempt did not settle before the backoff")
		}
		if got := trace.snapshot(); !slices.Equal(got, []string{"enter a", "exit a"}) {
			t.Fatalf("events while the retry parks = %v, want one settled invocation", got)
		}

		doneB := drainReadmission(mf, ctx)
		if got := <-entered; got != "a/2" {
			t.Fatalf("contender entry = %q, want a/2", got)
		}
		if got := a.calls(); got != 2 {
			t.Fatalf("provider starts while the retry waits = %d, want 2", got)
		}
		if got := trace.snapshot(); !slices.Equal(got, []string{"enter a", "exit a", "enter a"}) {
			t.Fatalf("events while the contender holds = %v, want the contender inside a free slot", got)
		}

		// Advance the fake clock past the retry's scheduled wake while the
		// contender still holds the slot: the retry must stay out of the
		// provider and out of admission until the release.
		time.Sleep(retry.DefaultBackoff + time.Minute)
		synctest.Wait()
		if got := a.calls(); got != 2 {
			t.Fatalf("provider starts after the backoff elapsed = %d, want 2: the retry must wait for the held slot", got)
		}
		if got := trace.snapshot(); len(got) != 3 {
			t.Fatalf("events after the backoff elapsed = %v, want no third provider entry", got)
		}
		gaugesHeld, waitsHeld := sink.snapshot()
		if !slices.Equal(gaugesHeld, []float64{1, 0, 1}) || waitsHeld != 2 {
			t.Fatalf("occupancy %v acquisitions %d after the backoff elapsed, want no third admission acquisition", gaugesHeld, waitsHeld)
		}
		select {
		case res := <-doneA:
			t.Fatalf("retry completed while the contender held the slot: %v, %v", res.deltas, res.err)
		default:
		}

		close(hold)
		resB := <-doneB
		resA := <-doneA

		wantEvents := []string{"enter a", "exit a", "enter a", "exit a", "enter a", "exit a"}
		if got := trace.snapshot(); !slices.Equal(got, wantEvents) {
			t.Fatalf("provider events = %v, want %v", got, wantEvents)
		}
		if trace.overlaps() {
			t.Fatal("two provider invocations ran at once on the cap-one endpoint")
		}
		if got := a.calls(); got != 3 {
			t.Fatalf("provider starts = %d, want 3", got)
		}
		out.settled = 0
		for _, key := range []string{"a/1", "a/2", "a/3"} {
			if a.returnedKey(key) {
				out.settled++
			}
		}
		out.starts = a.calls()
		out.events = trace.snapshot()
		out.overlap = trace.overlaps()
		out.gauges, out.queueWaits = sink.snapshot()
		out.retryDeltas, out.retryErr = resA.deltas, resA.err
		out.contenderDeltas, out.contenderErr = resB.deltas, resB.err
	})
	return out
}

// TestEndpointReadmission is the std owner witness for the admission-per-
// invocation scenarios: a retry's backoff holds no slot and re-acquires on
// re-entry, and a cap-one endpoint serves one live invocation at a time.
func TestEndpointReadmission(t *testing.T) {
	t.Run("chains.retry-backoff-releases-admission", func(t *testing.T) {
		out := runEndpointReadmission(t)
		if out.starts != 3 {
			t.Fatalf("provider starts = %d, want the failed attempt, the contender and the readmitted retry", out.starts)
		}
		if out.queueWaits != 3 {
			t.Fatalf("admission acquisitions = %d, want one per provider invocation", out.queueWaits)
		}
		if out.retryErr != nil || !slices.Equal(out.retryDeltas, []string{"readmitted"}) {
			t.Fatalf("retry call = %v, %v, want the readmitted answer", out.retryDeltas, out.retryErr)
		}
		if out.contenderErr != nil || !slices.Equal(out.contenderDeltas, []string{"contender"}) {
			t.Fatalf("contender call = %v, %v, want the contender answer", out.contenderDeltas, out.contenderErr)
		}
	})
	t.Run("chains.admission-cap-one-single-slot", func(t *testing.T) {
		out := runEndpointReadmission(t)
		if out.overlap {
			t.Fatal("two provider invocations ran at once on the cap-one endpoint")
		}
		// The release frees the slot before the gauge is read, so a
		// queued reacquisition can sample between them; only the quiescent
		// checkpoints are stable. Pin the final release, the three
		// admissions, the absence of provider overlap and the complete
		// calls — never an exact handoff series.
		if len(out.gauges) == 0 || out.gauges[len(out.gauges)-1] != 0 {
			t.Fatalf("occupancy gauge series = %v, want the final release to zero", out.gauges)
		}
		if out.queueWaits != 3 {
			t.Fatalf("admission acquisitions = %d, want one per provider invocation", out.queueWaits)
		}
		if out.settled != 3 {
			t.Fatalf("settled invocations = %d, want all three completions", out.settled)
		}
	})
}
