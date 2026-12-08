package limit_test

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
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/route"
	"github.com/victorzhuk/gohan/std/telemetry"
)

type asmModel struct {
	prof types.ModelProfile
	gen  func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool
}

func (m *asmModel) Profile() types.ModelProfile { return m.prof }

func (m *asmModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) { m.gen(ctx, yield) }
}

func collectAsm(seq iter.Seq2[types.ModelChunk, error]) ([]types.ModelChunk, error) {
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

// queueWaitTelemetry records the admission queue-wait observations the
// limit registry emits, so a real queue entry is observable before the
// attempt gains a slot.
type queueWaitTelemetry struct {
	mu   sync.Mutex
	recs []queueWaitRecord
}

type queueWaitRecord struct {
	profile string
	wait    float64
}

func (q *queueWaitTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (q *queueWaitTelemetry) Count(context.Context, string, int64, ...types.Attr) {}

func (q *queueWaitTelemetry) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	if name != telemetry.MetricModelQueueWait {
		return
	}
	rec := queueWaitRecord{wait: v}
	for _, a := range attrs {
		if a.Key == "profile" {
			rec.profile, _ = a.Value.(string)
		}
	}
	q.mu.Lock()
	q.recs = append(q.recs, rec)
	q.mu.Unlock()
}

func (q *queueWaitTelemetry) Gauge(context.Context, string, float64, ...types.Attr) {}

func (q *queueWaitTelemetry) snapshot() []queueWaitRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]queueWaitRecord(nil), q.recs...)
}

// sawQueueWait reports an observation of a positive wait at profile: only
// an attempt that actually queued on the saturated endpoint records one.
func (q *queueWaitTelemetry) sawQueueWait(profile string) bool {
	for _, rec := range q.snapshot() {
		if rec.profile == profile && rec.wait > 0 {
			return true
		}
	}
	return false
}

// model.bulkhead-hedge-admission drives the assembled standard chain: a
// pinned call without run identity holds B's cap-one slot while a hedged
// call with run identity waits for it, observes its cancellation, keeps the
// accounting neutral, and the slot releases for a fresh acquirer.
func TestBulkheadHedgeAdmission(t *testing.T) {
	t.Run("model.bulkhead-hedge-admission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				hedgeAfter    = time.Millisecond
				hedgeDeadline = 5 * time.Millisecond
			)
			timeoutCause := errors.New("hedged call deadline reached")
			profA := types.ModelProfile{Name: "a", MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
			profB := types.ModelProfile{Name: "b", MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
			var (
				mu       sync.Mutex
				bEntered int
			)
			heldB := make(chan struct{})
			mA := &asmModel{prof: profA, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				<-ctx.Done()
				return true
			}}
			mB := &asmModel{prof: profB, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				mu.Lock()
				bEntered++
				n := bEntered
				mu.Unlock()
				if n == 1 {
					close(heldB)
					<-ctx.Done()
					return true
				}
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-ok"}, nil)
			}}
			r, err := route.NewRouter([]types.Model{mA, mB},
				route.WithBreaker("a", route.NewBreaker(route.WithOpenThreshold(2))),
				route.WithBreaker("b", route.NewBreaker(route.WithOpenThreshold(2))),
			)
			if err != nil {
				t.Fatal(err)
			}
			ch := std.ModelChain(r, std.WithHedgePolicy(hedge.HedgePolicy{After: hedgeAfter}))
			bypass := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{}, errors.New("terminal bypass"))
				}
			}
			call := bypass
			for i := len(ch) - 1; i >= 0; i-- {
				if ch[i].Use != nil {
					call = ch[i].Use(call)
				}
			}
			terminal := func(m types.Model) types.ModelFunc { return m.Generate }

			pinCtx, pinCancel := context.WithCancelCause(route.WithTarget(
				chains.WithAttemptTerminal(context.Background(), terminal), "b"))
			pinDone := make(chan error, 1)
			go func() {
				_, err := collectAsm(call(pinCtx, types.ModelRequest{}))
				pinDone <- err
			}()
			<-heldB

			// One failover-eligible failure per endpoint leaves both
			// breakers Closed at the threshold of two. That history is the
			// witness the cancelled attempts must preserve.
			seedFailure := func(name string) {
				r.RecordFailure(name, &types.ModelError{Class: types.ClassTransient, Provider: name})
			}
			for _, name := range []string{"a", "b"} {
				seedFailure(name)
				if state := r.Breaker(name).State(); state != route.Closed {
					t.Fatalf("%s breaker after one failure = %v, want closed under the threshold", name, state)
				}
			}

			sink := &hedge.Sink{}
			hCtx, hCancel := context.WithTimeoutCause(
				hedge.WithSink(types.WithRunInfo(
					chains.WithAttemptTerminal(context.Background(), terminal),
					types.RunInfo{RunID: "r1"}), sink),
				hedgeDeadline, timeoutCause)
			defer hCancel()

			start := time.Now()
			hedgeDone := make(chan error, 1)
			go func() {
				_, err := collectAsm(call(hCtx, types.ModelRequest{}))
				hedgeDone <- err
			}()
			hedgeErr := <-hedgeDone
			if elapsed := time.Since(start); elapsed != hedgeDeadline {
				t.Fatalf("hedged call elapsed = %v, want the known %v deadline (hedge timer fired at %v)",
					elapsed, hedgeDeadline, hedgeAfter)
			}
			if !errors.Is(hedgeErr, timeoutCause) {
				t.Fatalf("hedged call err = %v, want the timeout cause %v", hedgeErr, timeoutCause)
			}
			if attempts, _ := sink.Outcome(); attempts != 2 {
				t.Fatalf("hedge sink attempts = %d, want 2: primary entered, secondary started", attempts)
			}
			mu.Lock()
			entered := bEntered
			mu.Unlock()
			if entered != 1 {
				t.Fatalf("b entries = %d, want 1: B must not enter again while the secondary waits", entered)
			}
			for _, name := range []string{"a", "b"} {
				if state := r.Breaker(name).State(); state != route.Closed {
					t.Fatalf("%s breaker after the timeout = %v, want closed: the cancelled attempts record no failure", name, state)
				}
			}

			// Positive control for the accounting: the second eligible
			// failure on each endpoint crosses the threshold and opens it.
			for _, name := range []string{"a", "b"} {
				seedFailure(name)
				if state := r.Breaker(name).State(); state != route.Open {
					t.Fatalf("%s breaker after two failures = %v, want open", name, state)
				}
			}
			// Restore B only; the fresh pinned call below proves the held
			// slot is reusable, not the failure history.
			r.RecordSuccess("b")

			pinCancel(errors.New("pinned caller gave up"))
			if err := <-pinDone; err != nil {
				t.Fatalf("pinned call: %v", err)
			}
			synctest.Wait()
			freshCtx := route.WithTarget(
				chains.WithAttemptTerminal(context.Background(), terminal), "b")
			chunks, err := collectAsm(call(freshCtx, types.ModelRequest{}))
			if err != nil || len(chunks) == 0 || chunks[0].Delta != "b-ok" {
				t.Fatalf("fresh pinned call = %v, err %v, want b-ok after the release", chunks, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if bEntered != 2 {
				t.Fatalf("b entries = %d, want 2 after the released slot was reacquired", bEntered)
			}
		})
	})
}

// TestBulkheadQueuedHalfOpenRefusal proves a pinned attempt queued on the
// endpoint's cap-one slot is refused closed-only once the breaker turned
// half-open while it waited: the refusal consumes no probe, records no
// failure and keeps the breaker half-open for the next contender.
func TestBulkheadQueuedHalfOpenRefusal(t *testing.T) {
	t.Run("queued pinned slot waits out the cap and refuses half-open without a probe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				hedgeAfter    = 20 * time.Millisecond
				hedgeDeadline = 100 * time.Millisecond
			)
			timeoutCause := errors.New("hedged call deadline reached")
			profA := types.ModelProfile{Name: "a", Caps: types.Caps{Streaming: true}}
			profB := types.ModelProfile{Name: "b", MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
			var (
				mu       sync.Mutex
				aEntered int
				bEntered int
			)
			aSignalled := make(chan struct{})
			bSignalled := make(chan struct{})
			mA := &asmModel{prof: profA, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				mu.Lock()
				aEntered++
				n := aEntered
				mu.Unlock()
				if n == 1 {
					close(aSignalled)
				}
				<-ctx.Done()
				return yield(types.ModelChunk{}, ctx.Err())
			}}
			mB := &asmModel{prof: profB, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				mu.Lock()
				bEntered++
				n := bEntered
				mu.Unlock()
				if n == 1 {
					close(bSignalled)
				}
				<-ctx.Done()
				return yield(types.ModelChunk{}, ctx.Err())
			}}
			r, err := route.NewRouter([]types.Model{mA, mB},
				route.WithBreaker("a", route.NewBreaker(route.WithOpenThreshold(5))),
				route.WithBreaker("b", route.NewBreaker(
					route.WithOpenThreshold(1),
					route.WithWindow(5*time.Millisecond),
					route.WithHalfOpenDelay(5*time.Millisecond),
				)),
			)
			if err != nil {
				t.Fatal(err)
			}
			ch := std.ModelChain(r, std.WithHedgePolicy(hedge.HedgePolicy{After: hedgeAfter}))
			terminal := func(m types.Model) types.ModelFunc { return m.Generate }
			bypass := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{}, errors.New("terminal bypass"))
				}
			}
			callFn := bypass
			for i := len(ch) - 1; i >= 0; i-- {
				if ch[i].Use != nil {
					callFn = ch[i].Use(callFn)
				}
			}

			// The holder pins b and keeps its cap-one slot. Its breaker is
			// closed at entry, so the grant is a plain closed-only lease.
			pinCtx, pinCancel := context.WithCancelCause(route.WithTarget(
				chains.WithAttemptTerminal(context.Background(), terminal), "b"))
			pinDone := make(chan error, 1)
			go func() {
				_, err := collectAsm(callFn(pinCtx, types.ModelRequest{}))
				pinDone <- err
			}()
			<-bSignalled

			sink := &hedge.Sink{}
			hCtx, hCancel := context.WithTimeoutCause(
				hedge.WithSink(types.WithRunInfo(
					chains.WithAttemptTerminal(context.Background(), terminal),
					types.RunInfo{RunID: "r1"}), sink),
				hedgeDeadline, timeoutCause)
			defer hCancel()
			hedgeDone := make(chan error, 1)
			go func() {
				_, err := collectAsm(callFn(hCtx, types.ModelRequest{}))
				hedgeDone <- err
			}()

			// The primary enters a; the hedge timer must fire while b is
			// still closed, so the secondary pins b and queues on the
			// holder's cap-one slot.
			<-aSignalled
			time.Sleep(hedgeAfter)
			synctest.Wait()
			if attempts, _ := sink.Outcome(); attempts != 2 {
				t.Fatalf("hedge sink attempts = %d, want 2: the timer must fire while b is still closed", attempts)
			}

			// Positive control for the queue: a waiter on b's admission
			// cannot take a slot from the holder, and its cancelled wait is
			// the registry's stable admission metric. Once the wait is
			// recorded, the hedge secondary is the only other attempt
			// blocked before b's provider.
			queueTel := &queueWaitTelemetry{}
			tel, err := telemetry.Build(queueTel, telemetry.DefaultMetrics)
			if err != nil {
				t.Fatalf("telemetry build: %v", err)
			}
			probeCtx, probeCancel := context.WithCancelCause(route.WithTarget(
				chains.WithAttemptTerminal(types.WithTelemetry(context.Background(), tel), terminal), "b"))
			probeDone := make(chan error, 1)
			go func() {
				_, err := collectAsm(callFn(probeCtx, types.ModelRequest{}))
				probeDone <- err
			}()
			synctest.Wait()
			time.Sleep(time.Millisecond)
			probeCancel(errors.New("queue probe gave up"))
			if err := <-probeDone; err == nil {
				t.Fatal("queue probe err = nil, want the caller's cancel cause")
			}
			synctest.Wait()
			if !queueTel.sawQueueWait("b") {
				t.Fatalf("no positive queue-wait observation for b: %v", queueTel.snapshot())
			}

			// One eligible failure opens b; the window passes while the
			// secondary waits, so the breaker turns half-open under the
			// queued attempt.
			r.RecordFailure("b", &types.ModelError{Class: types.ClassTransient, Provider: "b"})
			if state := r.Breaker("b").State(); state != route.Open {
				t.Fatalf("b breaker after one failure = %v, want open", state)
			}
			time.Sleep(15 * time.Millisecond)
			if state := r.Breaker("b").State(); state != route.HalfOpen {
				t.Fatalf("b breaker after the window = %v, want half-open under the queued attempt", state)
			}

			// The holder gives up: its slot frees, the queued secondary
			// acquires it, claims b and is refused closed-only — no probe.
			pinCancel(errors.New("pinned caller gave up"))
			if err := <-pinDone; err == nil {
				t.Fatal("holder call err = nil, want the caller's cancel cause")
			}
			synctest.Wait()
			mu.Lock()
			entered := bEntered
			mu.Unlock()
			if entered != 1 {
				t.Fatalf("b entries = %d, want 1: the queued attempt must refuse before the provider", entered)
			}
			if state := r.Breaker("b").State(); state != route.HalfOpen {
				t.Fatalf("b breaker after the refusal = %v, want half-open: the refusal consumed no probe", state)
			}

			// The refusal stays internal: the hedged call ends on the
			// caller's deadline, not on the refusal.
			time.Sleep(hedgeDeadline)
			if err := <-hedgeDone; !errors.Is(err, timeoutCause) {
				t.Fatalf("hedged call err = %v, want the timeout cause %v", err, timeoutCause)
			}
			if attempts, _ := sink.Outcome(); attempts != 2 {
				t.Fatalf("hedge sink attempts = %d, want 2", attempts)
			}
			mu.Lock()
			defer mu.Unlock()
			if aEntered != 1 {
				t.Fatalf("a entries = %d, want 1", aEntered)
			}
			if bEntered != 1 {
				t.Fatalf("b entries = %d, want 1 after the refusal", bEntered)
			}
		})
	})
}
