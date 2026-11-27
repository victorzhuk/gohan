package limit

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/retry"
	"github.com/victorzhuk/gohan/std/telemetry"
)

type bulkModel struct {
	profile types.ModelProfile
	keyID   string
	gen     func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool

	mu      sync.Mutex
	entered int
}

func (m *bulkModel) Profile() types.ModelProfile { return m.profile }

func (m *bulkModel) ProviderKeyID() string { return m.keyID }

func (m *bulkModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.mu.Lock()
	m.entered++
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		m.gen(ctx, yield)
	}
}

func (m *bulkModel) entries() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entered
}

// admittedBulkModel carries an admission-wrapped stream behind the Model
// interface, the way a hedge target's secondary attempt is served.
type admittedBulkModel struct {
	types.Model
	generate types.ModelFunc
}

func (m admittedBulkModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return m.generate(ctx, req)
}

func chunkOut(yield func(types.ModelChunk, error) bool) bool {
	return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "x"}, nil)
}

type bulkObservation struct {
	name  string
	v     float64
	attrs []types.Attr
}

type bulkSink struct {
	mu      sync.Mutex
	gauges  []bulkObservation
	records []bulkObservation
}

func (s *bulkSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *bulkSink) Count(context.Context, string, int64, ...types.Attr) {}

func (s *bulkSink) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, bulkObservation{name: name, v: v, attrs: attrs})
}

func (s *bulkSink) Gauge(_ context.Context, name string, v float64, attrs ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gauges = append(s.gauges, bulkObservation{name: name, v: v, attrs: attrs})
}

func (s *bulkSink) snapshot() ([]bulkObservation, []bulkObservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bulkObservation(nil), s.gauges...), append([]bulkObservation(nil), s.records...)
}

func telemetryContext(t *testing.T, sink *bulkSink) context.Context {
	t.Helper()
	m, err := telemetry.Build(sink, telemetry.DefaultMetrics)
	if err != nil {
		t.Fatalf("telemetry build: %v", err)
	}
	return types.WithTelemetry(context.Background(), m)
}

func consumeAttempt(call types.ModelFunc, ctx context.Context, req types.ModelRequest, onChunk func()) <-chan error {
	errc := make(chan error, 1)
	go func() {
		var last error
		for _, err := range call(ctx, req) {
			if err != nil {
				last = err
				continue
			}
			if onChunk != nil {
				onChunk()
			}
		}
		errc <- last
	}()
	return errc
}

func assertProfileOnlyAttrs(t *testing.T, obs []bulkObservation, profile string) {
	t.Helper()
	for _, o := range obs {
		if len(o.attrs) != 1 {
			t.Fatalf("%s carried %d attrs, want only the profile label", o.name, len(o.attrs))
		}
		a := o.attrs[0]
		if a.Key != "profile" || a.Value != profile {
			t.Fatalf("%s carried attr %s=%v, want profile=%s", o.name, a.Key, a.Value, profile)
		}
	}
}

func TestBulkheadAdmission(t *testing.T) {
	t.Run("model.bulkhead-stream-lifetime", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			release := make(chan struct{})
			secondEntry := make(chan struct{})
			var calls atomic.Int64
			m := &bulkModel{profile: prof}
			m.gen = func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if calls.Add(1) == 1 {
					if !chunkOut(yield) {
						return false
					}
					<-release
					return true
				}
				close(secondEntry)
				return chunkOut(yield)
			}
			reg := newBulkhead()
			call := reg.admit(prof, "", m.Generate)
			ctx := context.Background()
			req := types.ModelRequest{}

			firstChunk := make(chan struct{})
			firstErr := consumeAttempt(call, ctx, req, sync.OnceFunc(func() { close(firstChunk) }))
			<-firstChunk

			secondErr := consumeAttempt(call, ctx, req, nil)
			synctest.Wait()
			if n := m.entries(); n != 1 {
				t.Fatalf("provider entries while the first stream is open = %d, want 1", n)
			}

			close(release)
			if err := <-firstErr; err != nil {
				t.Fatalf("first attempt: %v", err)
			}
			<-secondEntry
			if err := <-secondErr; err != nil {
				t.Fatalf("second attempt: %v", err)
			}
			if got := reg.ends[bulkheadKey{profile: prof.Name}].InFlight(); got != 0 {
				t.Fatalf("in-flight after both attempts = %d, want 0", got)
			}
		})
	})

	t.Run("model.bulkhead-fallback-isolation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			profA := types.ModelProfile{Name: "a", MaxInFlight: 1}
			profB := types.ModelProfile{Name: "b", MaxInFlight: 1}
			releaseA := make(chan struct{})
			mA := &bulkModel{profile: profA, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !chunkOut(yield) {
					return false
				}
				<-releaseA
				return true
			}}
			mB := &bulkModel{profile: profB, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				return chunkOut(yield)
			}}
			reg := newBulkhead()
			ctx := context.Background()
			req := types.ModelRequest{}
			callA := reg.admit(profA, "", mA.Generate)
			callB := reg.admit(profB, "", mB.Generate)

			aChunk := make(chan struct{})
			aErr := consumeAttempt(callA, ctx, req, sync.OnceFunc(func() { close(aChunk) }))
			<-aChunk

			if err := <-consumeAttempt(callB, ctx, req, nil); err != nil {
				t.Fatalf("profile B attempt: %v", err)
			}
			if mA.entries() != 1 || mB.entries() != 1 {
				t.Fatalf("entries a=%d b=%d, want 1 and 1", mA.entries(), mB.entries())
			}
			if got := reg.ends[bulkheadKey{profile: "a"}].InFlight(); got != 1 {
				t.Fatalf("profile A in-flight = %d, want 1", got)
			}
			close(releaseA)
			if err := <-aErr; err != nil {
				t.Fatalf("profile A attempt: %v", err)
			}
		})
	})

	t.Run("model.bulkhead-cancelled-queue", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			release := make(chan struct{})
			m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !chunkOut(yield) {
					return false
				}
				<-release
				return true
			}}
			reg := newBulkhead()
			call := reg.admit(prof, "", m.Generate)
			ctx := context.Background()
			req := types.ModelRequest{}

			firstChunk := make(chan struct{})
			firstErr := consumeAttempt(call, ctx, req, sync.OnceFunc(func() { close(firstChunk) }))
			<-firstChunk

			queuedCtx, cancel := context.WithCancel(ctx)
			queuedErr := consumeAttempt(call, queuedCtx, req, nil)
			synctest.Wait()
			cancel()
			if err := <-queuedErr; !errors.Is(err, context.Canceled) {
				t.Fatalf("queued attempt err = %v, want context.Canceled", err)
			}
			if n := m.entries(); n != 1 {
				t.Fatalf("provider entries = %d, want 1: the cancelled waiter must not enter the provider", n)
			}
			close(release)
			if err := <-firstErr; err != nil {
				t.Fatalf("first attempt: %v", err)
			}
		})
	})

	t.Run("model.bulkhead-retry-readmission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			var attempts atomic.Int64
			m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if attempts.Add(1) == 1 {
					yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassTransient, Provider: prof.Name})
					return true
				}
				return chunkOut(yield)
			}}
			reg := newBulkhead()
			admitted := reg.admit(prof, "", m.Generate)
			call := retry.Exponential(retry.WithMaxRetries(1), retry.WithBackoff(time.Minute))(admitted)

			if err := <-consumeAttempt(call, context.Background(), types.ModelRequest{}, nil); err != nil {
				t.Fatalf("retry attempt: %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("provider entries = %d, want 2", got)
			}
			if got := reg.ends[bulkheadKey{profile: prof.Name}].InFlight(); got != 0 {
				t.Fatalf("in-flight after the retry = %d, want 0", got)
			}
		})
	})

	t.Run("model.bulkhead-hedge-admission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			profA := types.ModelProfile{Name: "a", MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
			profB := types.ModelProfile{Name: "b", MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
			releaseA := make(chan struct{})
			releaseB := make(chan struct{})
			usageChunk := types.ModelChunk{Kind: types.DeltaReasoning, Usage: &types.Usage{}}
			mA := &bulkModel{profile: profA, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !yield(usageChunk, nil) {
					return false
				}
				select {
				case <-releaseA:
				case <-ctx.Done():
				}
				return true
			}}
			// The winner holds its stream open after the body chunk until
			// the consumer releases it; the hedge must forward the
			// winner's stream without cancelling it.
			var winnerCancelled atomic.Bool
			mB := &bulkModel{profile: profB, keyID: "kb", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !chunkOut(yield) {
					return false
				}
				select {
				case <-releaseB:
				case <-ctx.Done():
					winnerCancelled.Store(true)
				}
				if ctx.Err() != nil {
					winnerCancelled.Store(true)
				}
				return true
			}}
			reg := newBulkhead()
			primary := reg.admit(profA, "", mA.Generate)
			secondary := reg.admit(profB, mB.ProviderKeyID(), mB.Generate)
			step := hedge.New(hedge.HedgePolicy{
				After: time.Millisecond,
				Targets: func() []types.Model {
					return []types.Model{mA, admittedBulkModel{Model: mB, generate: secondary}}
				},
			})
			call := step(primary)

			if err := <-consumeAttempt(call, context.Background(), types.ModelRequest{}, sync.OnceFunc(func() { close(releaseB) })); err != nil {
				t.Fatalf("hedged call: %v", err)
			}
			if winnerCancelled.Load() {
				t.Fatal("the winning attempt was cancelled")
			}
			// The cancelled loser's release runs on the pump goroutine the
			// hedge drains; let it finish before reading occupancy.
			synctest.Wait()
			if mA.entries() != 1 || mB.entries() != 1 {
				t.Fatalf("entries a=%d b=%d, want both attempts entered", mA.entries(), mB.entries())
			}
			if got := reg.ends[bulkheadKey{profile: "a"}].InFlight() + reg.ends[bulkheadKey{profile: "b", key: "kb"}].InFlight(); got != 0 {
				t.Fatalf("in-flight total after the hedged call = %d, want 0", got)
			}
		})
	})

	t.Run("telemetry.bulkhead-occupancy", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 2}
			sink := &bulkSink{}
			ctx := telemetryContext(t, sink)
			reg := newBulkhead()
			mkCall := func(releaseCh chan struct{}) types.ModelFunc {
				m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					if !chunkOut(yield) {
						return false
					}
					<-releaseCh
					return true
				}}
				return reg.admit(prof, "", m.Generate)
			}
			req := types.ModelRequest{}

			holderRelease := make(chan struct{})
			holderChunk := make(chan struct{})
			holderErr := consumeAttempt(mkCall(holderRelease), ctx, req, sync.OnceFunc(func() { close(holderChunk) }))
			<-holderChunk
			otherRelease := make(chan struct{})
			otherErr := consumeAttempt(mkCall(otherRelease), ctx, req, nil)
			thirdRelease := make(chan struct{})
			thirdErr := consumeAttempt(mkCall(thirdRelease), ctx, req, nil)
			synctest.Wait()

			gauges, records := sink.snapshot()
			if len(gauges) == 0 || gauges[len(gauges)-1].name != telemetry.MetricModelInFlight || gauges[len(gauges)-1].v != 2 {
				t.Fatalf("occupancy gauge = %v, want a final observation of 2", gauges)
			}
			if len(records) != 2 {
				t.Fatalf("queue-wait observations = %d, want 2", len(records))
			}
			assertProfileOnlyAttrs(t, gauges, prof.Name)
			assertProfileOnlyAttrs(t, records, prof.Name)

			// The first attempt frees its slot, the waiter is admitted and
			// the third attempt's own wait is recorded.
			close(holderRelease)
			if err := <-holderErr; err != nil {
				t.Fatalf("first attempt: %v", err)
			}
			close(thirdRelease)
			if err := <-thirdErr; err != nil {
				t.Fatalf("third attempt: %v", err)
			}
			synctest.Wait()
			gauges, records = sink.snapshot()
			if len(records) != 3 {
				t.Fatalf("queue-wait observations after the waiter left the queue = %d, want 3", len(records))
			}
			var sawOccupancy1 bool
			for _, g := range gauges {
				if g.name == telemetry.MetricModelInFlight && g.v == 1 {
					sawOccupancy1 = true
				}
			}
			if !sawOccupancy1 {
				t.Fatalf("no occupancy observation of 1 after the release: %v", gauges)
			}

			close(otherRelease)
			if err := <-otherErr; err != nil {
				t.Fatalf("second attempt: %v", err)
			}
			synctest.Wait()
			gauges, _ = sink.snapshot()
			if last := gauges[len(gauges)-1]; last.v != 0 {
				t.Fatalf("final occupancy = %v, want 0", last)
			}
		})
	})

	t.Run("telemetry.bulkhead-cancelled-wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			release := make(chan struct{})
			m := &bulkModel{profile: prof, keyID: "cred-secret-9", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !chunkOut(yield) {
					return false
				}
				<-release
				return true
			}}
			sink := &bulkSink{}
			ctx := telemetryContext(t, sink)
			reg := newBulkhead()
			call := reg.admit(prof, m.ProviderKeyID(), m.Generate)
			req := types.ModelRequest{}

			firstChunk := make(chan struct{})
			firstErr := consumeAttempt(call, ctx, req, sync.OnceFunc(func() { close(firstChunk) }))
			<-firstChunk

			queuedCtx, cancel := context.WithCancel(ctx)
			queuedErr := consumeAttempt(call, queuedCtx, req, nil)
			synctest.Wait()
			cancel()
			if err := <-queuedErr; !errors.Is(err, context.Canceled) {
				t.Fatalf("queued attempt err = %v, want context.Canceled", err)
			}
			close(release)
			if err := <-firstErr; err != nil {
				t.Fatalf("first attempt: %v", err)
			}

			gauges, records := sink.snapshot()
			if len(records) != 2 {
				t.Fatalf("queue-wait observations = %d, want one admitted and one cancelled", len(records))
			}
			assertProfileOnlyAttrs(t, gauges, prof.Name)
			assertProfileOnlyAttrs(t, records, prof.Name)
			for _, o := range append(append([]bulkObservation(nil), gauges...), records...) {
				for _, a := range o.attrs {
					if v, ok := a.Value.(string); ok && strings.Contains(v, "cred-secret-9") {
						t.Fatalf("%s carried the credential identity %q", o.name, v)
					}
				}
			}
		})
	})

	t.Run("zero cap passes through untouched", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p"}
			m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				return chunkOut(yield)
			}}
			sink := &bulkSink{}
			reg := newBulkhead()
			call := reg.admit(prof, "", m.Generate)
			if err := <-consumeAttempt(call, telemetryContext(t, sink), types.ModelRequest{}, nil); err != nil {
				t.Fatalf("uncapped attempt: %v", err)
			}
			if n := m.entries(); n != 1 {
				t.Fatalf("provider entries = %d, want 1", n)
			}
			if len(reg.ends) != 0 {
				t.Fatalf("registry created %d endpoints, want none", len(reg.ends))
			}
			gauges, records := sink.snapshot()
			if len(gauges) != 0 || len(records) != 0 {
				t.Fatalf("uncapped attempt emitted metrics: %v %v", gauges, records)
			}
		})
	})

	t.Run("conflicting caps error without provider entry", func(t *testing.T) {
		prof3 := types.ModelProfile{Name: "p", MaxInFlight: 3}
		prof5 := types.ModelProfile{Name: "p", MaxInFlight: 5}
		m := &bulkModel{profile: prof3, keyID: "cred-secret-9", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
			return chunkOut(yield)
		}}
		reg := newBulkhead()
		c3 := reg.admit(prof3, m.ProviderKeyID(), m.Generate)
		c5 := reg.admit(prof5, m.ProviderKeyID(), m.Generate)

		err := <-consumeAttempt(c5, context.Background(), types.ModelRequest{}, nil)
		if err == nil {
			t.Fatal("conflicting cap returned no error")
		}
		for _, want := range []string{"p", "max_in_flight", "5", "3"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q named", err, want)
			}
		}
		if strings.Contains(err.Error(), "cred-secret-9") {
			t.Fatalf("err = %v, the credential identity must not be named", err)
		}
		if n := m.entries(); n != 0 {
			t.Fatalf("provider entries = %d, want 0", n)
		}
		if err := <-consumeAttempt(c3, context.Background(), types.ModelRequest{}, nil); err != nil {
			t.Fatalf("capped attempt: %v", err)
		}
	})

	t.Run("provider error releases the slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			var calls atomic.Int64
			m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if calls.Add(1) == 1 {
					yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassPermanent, Provider: prof.Name})
					return true
				}
				return chunkOut(yield)
			}}
			reg := newBulkhead()
			call := reg.admit(prof, "", m.Generate)
			ctx := context.Background()
			req := types.ModelRequest{}

			if err := <-consumeAttempt(call, ctx, req, nil); err == nil {
				t.Fatal("provider error was not surfaced")
			}
			end := reg.ends[bulkheadKey{profile: prof.Name}]
			if got := end.InFlight(); got != 0 {
				t.Fatalf("in-flight after the provider error = %d, want 0", got)
			}
			if err := <-consumeAttempt(call, ctx, req, nil); err != nil {
				t.Fatalf("attempt after the failed one: %v", err)
			}
		})
	})

	t.Run("early consumer break releases the slot", func(t *testing.T) {
		prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
		m := &bulkModel{profile: prof, gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
			return chunkOut(yield)
		}}
		reg := newBulkhead()
		call := reg.admit(prof, "", m.Generate)
		for _, err := range call(context.Background(), types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("attempt: %v", err)
			}
			break
		}
		if got := reg.ends[bulkheadKey{profile: prof.Name}].InFlight(); got != 0 {
			t.Fatalf("in-flight after the consumer break = %d, want 0", got)
		}
	})

	t.Run("independent credentials hold independent slots", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			prof := types.ModelProfile{Name: "p", MaxInFlight: 1}
			release := make(chan struct{})
			mA := &bulkModel{profile: prof, keyID: "k1", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				if !chunkOut(yield) {
					return false
				}
				<-release
				return true
			}}
			mB := &bulkModel{profile: prof, keyID: "k2", gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				return chunkOut(yield)
			}}
			reg := newBulkhead()
			callA := reg.admit(prof, mA.ProviderKeyID(), mA.Generate)
			callB := reg.admit(prof, mB.ProviderKeyID(), mB.Generate)
			ctx := context.Background()
			req := types.ModelRequest{}

			aChunk := make(chan struct{})
			aErr := consumeAttempt(callA, ctx, req, sync.OnceFunc(func() { close(aChunk) }))
			<-aChunk

			if err := <-consumeAttempt(callB, ctx, req, nil); err != nil {
				t.Fatalf("second credential attempt: %v", err)
			}
			if mA.entries() != 1 || mB.entries() != 1 {
				t.Fatalf("entries k1=%d k2=%d, want both entered", mA.entries(), mB.entries())
			}
			if len(reg.ends) != 2 {
				t.Fatalf("registry endpoints = %d, want one per credential identity", len(reg.ends))
			}
			close(release)
			if err := <-aErr; err != nil {
				t.Fatalf("first credential attempt: %v", err)
			}
		})
	})
}
