package route

import (
	"context"
	"errors"
	"iter"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type fakeModel struct {
	profile types.ModelProfile
	calls   int
	streams [][]streamItem
}

type streamItem struct {
	chunk types.ModelChunk
	err   error
}

func (f *fakeModel) Profile() types.ModelProfile { return f.profile }

func (f *fakeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		stream := f.streams[f.calls]
		f.calls++
		for _, item := range stream {
			if !yield(item.chunk, item.err) {
				return
			}
			if item.err != nil {
				return
			}
		}
	}
}

func newFakeModel(name string, class types.LatencyClass, streams ...[]streamItem) *fakeModel {
	return &fakeModel{
		profile: types.ModelProfile{Name: name, LatencyClass: class},
		streams: streams,
	}
}

func transientErr(provider string) error {
	return &types.ModelError{Class: types.ClassTransient, Provider: provider, Status: 500}
}

func rateLimitedErr(provider string) error {
	return &types.ModelError{Class: types.ClassRateLimited, Provider: provider, Status: 429}
}

func textChunk(text string) streamItem {
	return streamItem{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: text}}
}

func okStream(text string) []streamItem { return []streamItem{textChunk(text)} }

// call runs one request through the fallback middleware over the router and
// drains the stream.
func call(t *testing.T, r *Router, opts ...FallbackOption) ([]types.ModelChunk, error) {
	t.Helper()
	stream := Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate }, opts...)(context.Background(), types.ModelRequest{})
	var chunks []types.ModelChunk
	var err error
	for chunk, e := range stream {
		if e != nil {
			err = e
			break
		}
		chunks = append(chunks, chunk)
	}
	return chunks, err
}

func TestEndpointRouting(t *testing.T) {
	t.Run("model.breaker-opens", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			primary := newFakeModel("primary", types.Interactive,
				[]streamItem{{err: transientErr("primary")}},
				[]streamItem{{err: transientErr("primary")}},
				okStream("recovered"),
			)
			secondary := newFakeModel("secondary", types.Interactive,
				okStream("from-secondary"),
				okStream("from-secondary"),
			)
			router, err := NewRouter([]types.Model{primary, secondary},
				WithBreaker("primary", NewBreaker(
					WithOpenThreshold(2),
					WithWindow(time.Second),
					WithHalfOpenDelay(time.Second),
				)),
			)
			if err != nil {
				t.Fatalf("NewRouter: %v", err)
			}

			// Two transient failures open the breaker; each call fails over
			// to the secondary.
			for range 2 {
				chunks, err := call(t, router)
				if err != nil {
					t.Fatalf("failover call: %v", err)
				}
				if len(chunks) == 0 || chunks[0].Delta != "from-secondary" {
					t.Fatalf("chunks = %v, want secondary's chunk", chunks)
				}
			}
			if got := router.Candidates(); got[0].Profile().Name != "secondary" {
				t.Fatalf("candidates = %v, want the open primary skipped", names(got))
			}

			// After the window plus the half-open delay one probe is
			// admitted; its success closes the breaker.
			time.Sleep(2 * time.Second)
			chunks, err := call(t, router)
			if err != nil {
				t.Fatalf("probe call: %v", err)
			}
			if len(chunks) == 0 || chunks[0].Delta != "recovered" {
				t.Fatalf("probe chunks = %v, want primary's recovered chunk", chunks)
			}
			if primary.calls != 3 {
				t.Fatalf("primary calls = %d, want the probe on the primary", primary.calls)
			}
			if got := router.Candidates(); got[0].Profile().Name != "primary" {
				t.Fatalf("candidates = %v, want the breaker closed again", names(got))
			}
		})
	})

	t.Run("model.429-fails-over-without-retry", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{err: rateLimitedErr("primary")}},
		)
		secondary := newFakeModel("secondary", types.Interactive, okStream("ok"))
		router, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		var served string
		chunks, err := call(t, router, WithServed(func(m types.Model) { served = m.Profile().Name }))
		if err != nil {
			t.Fatalf("failover call: %v", err)
		}
		if len(chunks) == 0 || chunks[0].Delta != "ok" {
			t.Fatalf("chunks = %v, want secondary's ok chunk", chunks)
		}
		if primary.calls != 1 {
			t.Fatalf("primary calls = %d, want exactly one: a 429 never retries the same endpoint", primary.calls)
		}
		if secondary.calls != 1 || served != "secondary" {
			t.Fatalf("secondary calls = %d, served = %q, want failover to and charge on secondary", secondary.calls, served)
		}
	})

	t.Run("chains.fallback-charged", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{err: transientErr("primary")}},
		)
		fallbackModel := newFakeModel("fallback", types.Interactive, okStream("fallback-answer"))
		router, err := NewRouter([]types.Model{primary, fallbackModel})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		var served types.Model
		chunks, err := call(t, router, WithServed(func(m types.Model) { served = m }))
		if err != nil {
			t.Fatalf("fallback call: %v", err)
		}
		if len(chunks) == 0 || chunks[0].Delta != "fallback-answer" {
			t.Fatalf("chunks = %v, want the fallback's answer", chunks)
		}
		if served == nil || served.Profile().Name != "fallback" {
			t.Fatalf("served endpoint = %v, want fallback", served)
		}
		// The charging half (budget charged with the fallback's usage) needs
		// RunLimits, row 23.7; WithServed is the charging point that row
		// wires, and the failover metric is row 28.
	})

	t.Run("static-strategy", func(t *testing.T) {
		a := newFakeModel("a", types.Batch, okStream("a"))
		b := newFakeModel("b", types.Interactive, okStream("b"))
		router, err := NewRouter([]types.Model{a, b})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		got := router.Candidates()
		if got[0].Profile().Name != "a" || got[1].Profile().Name != "b" {
			t.Fatalf("static order = %v, want declaration order a,b", names(got))
		}
	})

	t.Run("latency-class-strategy", func(t *testing.T) {
		batch := newFakeModel("batch", types.Batch, okStream("batch"))
		agent := newFakeModel("agentic", types.Agentic, okStream("agentic"))
		router, err := NewRouter([]types.Model{batch, agent}, WithLatencyClass(types.Agentic))
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		got := router.Candidates()
		if got[0].Profile().Name != "agentic" || got[1].Profile().Name != "batch" {
			t.Fatalf("class order = %v, want agentic first", names(got))
		}
	})

	t.Run("half-open-probe-single-slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b := NewBreaker(WithOpenThreshold(1), WithWindow(time.Second), WithHalfOpenDelay(0))
			if !b.Allow() {
				t.Fatal("closed breaker denied a call")
			}
			b.Record(transientErr("p"))
			if b.Allow() {
				t.Fatal("open breaker admitted a call")
			}
			time.Sleep(time.Second)
			if !b.Allow() {
				t.Fatal("half-open probe denied after the window")
			}
			if b.Allow() {
				t.Fatal("second call admitted while the probe is in flight")
			}
			b.Record(transientErr("p"))
			if b.Allow() {
				t.Fatal("failed probe did not reopen the breaker")
			}
		})
	})

	t.Run("exhausted-fallback-list", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{err: transientErr("primary")}},
		)
		secondary := newFakeModel("secondary", types.Interactive,
			[]streamItem{{err: rateLimitedErr("secondary")}},
		)
		router, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		_, err = call(t, router)
		me, ok := errors.AsType[*types.ModelError](err)
		if !ok || me.Class != types.ClassRateLimited {
			t.Fatalf("err = %v, want the last endpoint's ClassRateLimited surfaced", err)
		}
		if primary.calls != 1 || secondary.calls != 1 {
			t.Fatalf("calls = %d/%d, want one attempt per endpoint", primary.calls, secondary.calls)
		}
	})
}

// callTerminal drains a call and returns the chunk the error arrived on.
func callTerminal(t *testing.T, r *Router, opts ...FallbackOption) ([]types.ModelChunk, types.ModelChunk, error) {
	t.Helper()
	stream := Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate }, opts...)(context.Background(), types.ModelRequest{})
	var chunks []types.ModelChunk
	var terminal types.ModelChunk
	var err error
	for chunk, e := range stream {
		if e != nil {
			terminal, err = chunk, e
			break
		}
		chunks = append(chunks, chunk)
	}
	return chunks, terminal, err
}

// TestTerminalErrorChunk pins the fallback's terminal chunk handling: a
// surfaced attempt keeps the chunk carrying its measured usage, a
// failed-over attempt's chunk never reaches the caller, and an exhausted
// candidate list surfaces the last attempt's chunk.
func TestTerminalErrorChunk(t *testing.T) {
	permanent := func(provider string) error {
		return &types.ModelError{Class: types.ClassPermanent, Provider: provider}
	}

	t.Run("non-failover error surfaces its chunk", func(t *testing.T) {
		usage := &types.Usage{InputTokens: 7}
		me := permanent("primary")
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{chunk: types.ModelChunk{Usage: usage}, err: me}})
		r, err := NewRouter([]types.Model{primary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		chunks, terminal, err := callTerminal(t, r)
		if err != me {
			t.Fatalf("err = %v, want the endpoint's own error", err)
		}
		if len(chunks) != 0 || terminal.Usage != usage {
			t.Fatalf("chunks = %v, terminal = %v, want only the measured terminal chunk", chunks, terminal)
		}
	})

	t.Run("failed-over attempt's chunk stays behind", func(t *testing.T) {
		failed := &types.Usage{InputTokens: 900}
		served := &types.Usage{InputTokens: 10}
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{chunk: types.ModelChunk{Usage: failed}, err: transientErr("primary")}})
		secondary := newFakeModel("secondary", types.Interactive,
			[]streamItem{{chunk: types.ModelChunk{Usage: served}}})
		r, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		chunks, _, err := callTerminal(t, r)
		if err != nil {
			t.Fatalf("err = %v, want the secondary served", err)
		}
		if len(chunks) != 1 || chunks[0].Usage != served {
			t.Fatalf("chunks = %v, want only the serving endpoint's usage", chunks)
		}
	})

	t.Run("exhausted list surfaces the last chunk", func(t *testing.T) {
		failed := &types.Usage{InputTokens: 900}
		last := &types.Usage{InputTokens: 300}
		me := permanent("secondary")
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{chunk: types.ModelChunk{Usage: failed}, err: transientErr("primary")}})
		secondary := newFakeModel("secondary", types.Interactive,
			[]streamItem{{chunk: types.ModelChunk{Usage: last}, err: me}})
		r, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		_, terminal, err := callTerminal(t, r)
		if err != me {
			t.Fatalf("err = %v, want the last endpoint's error", err)
		}
		if terminal.Usage != last {
			t.Fatalf("terminal usage = %v, want the last attempt's measurement", terminal.Usage)
		}
	})
}

func names(models []types.Model) []string {
	var out []string
	for _, m := range models {
		out = append(out, m.Profile().Name)
	}
	return out
}

type failoverCount struct {
	name  string
	n     int64
	attrs map[string]any
}

type failoverSink struct {
	counts []failoverCount
}

func (s *failoverSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *failoverSink) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	rec := failoverCount{name: name, n: n, attrs: make(map[string]any, len(attrs))}
	for _, a := range attrs {
		rec.attrs[a.Key] = a.Value
	}
	s.counts = append(s.counts, rec)
}

func (s *failoverSink) Record(context.Context, string, float64, ...types.Attr) {}

func TestEndpointFailoverMetric(t *testing.T) {
	t.Run("rate-limited-handoff", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{{err: rateLimitedErr("primary")}},
		)
		secondary := newFakeModel("secondary", types.Interactive, okStream("ok"))
		r, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		sink := &failoverSink{}
		ctx := types.WithTelemetry(context.Background(), sink)
		for _, streamErr := range Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate })(ctx, types.ModelRequest{}) {
			if streamErr != nil {
				t.Fatalf("failover call: %v", streamErr)
			}
		}
		if len(sink.counts) != 1 {
			t.Fatalf("counts = %+v, want one failover metric", sink.counts)
		}
		got := sink.counts[0]
		if got.name != "gohan.model.failover" || got.n != 1 {
			t.Fatalf("metric = %+v, want one gohan.model.failover", got)
		}
		if got.attrs["class"] != "rate_limited" || got.attrs["target"] != "secondary" {
			t.Fatalf("attrs = %v, want class=rate_limited target=secondary", got.attrs)
		}
	})
}

func TestEndpointFallbackLeaseReleasedOnPanic(t *testing.T) {
	t.Run("half-open-probe-released", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive)
		secondary := newFakeModel("secondary", types.Interactive)
		breaker := NewBreaker(WithOpenThreshold(1), WithWindow(0), WithHalfOpenDelay(0))
		r, err := NewRouter([]types.Model{primary, secondary}, WithBreaker("primary", breaker))
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		breaker.Record(transientErr("primary"))
		chain := func(types.Model) types.ModelFunc {
			return func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(func(types.ModelChunk, error) bool) {
					panic("provider panic")
				}
			}
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("provider panic did not propagate")
				}
			}()
			for chunk, err := range Fallback(r, chain)(context.Background(), types.ModelRequest{}) {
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
