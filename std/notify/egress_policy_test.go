package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/egress"
	"github.com/victorzhuk/gohan/std/notify/webhook"
)

type inertTransport struct {
	hits atomic.Int64
}

func (t *inertTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.hits.Add(1)
	return nil, errors.New("inert transport reached")
}

type okTransport struct {
	hits atomic.Int64
}

func (t *okTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.hits.Add(1)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       http.NoBody,
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func TestEgressPolicyBinding(t *testing.T) {
	t.Run("binds the lane policy when no client is supplied", func(t *testing.T) {
		f := newFixture(t)
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read notice body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if !verifyNotice(t, "tenant-secret", r, raw) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)

		p := egressAllowAll()
		sender := webhook.New(
			func(string) (string, string, bool) { return server.URL, "whsec_" + b64("tenant-secret"), true },
			egress.Client(p),
		)
		seedFinish(t, f, "acme")
		d := New(f.runs, sender, nil, WithEgressPolicy(p), WithTelemetry(f.tel), WithClock(func() time.Time { return *f.dispNow }))
		if d.client == nil {
			t.Fatal("WithEgressPolicy left the dispatcher without a client")
		}
		if err := d.Deliver(t.Context()); err != nil {
			t.Fatalf("Deliver() error = %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("receiver hits = %d, want 1", hits.Load())
		}
		if f.tel.total(metricDelivered) != 1 {
			t.Fatalf("delivered count = %d, want 1", f.tel.total(metricDelivered))
		}
	})

	t.Run("binds the lane policy to a sink built with the default client", func(t *testing.T) {
		f := newFixture(t)
		audit := stores.NewMemoryAuditLog()
		inert := &inertTransport{}
		defaultClient := *http.DefaultClient
		defaultClient.Transport = inert
		p := types.EgressPolicy{
			Schemes: []string{"https"},
			Allow:   []string{"example.com"},
		}
		sender := webhook.New(
			func(string) (string, string, bool) {
				return "https://blocked.example.test/hook", "whsec_" + b64("tenant-secret"), true
			},
			&defaultClient,
		)
		seedFinish(t, f, "acme")
		d := New(f.runs, sender, nil, WithEgressPolicy(p), WithTelemetry(f.tel), WithClock(func() time.Time { return *f.dispNow }))
		ctx := gohan.WithDecisionAudit(t.Context(), audit)
		if err := d.Deliver(ctx); err != nil {
			t.Fatalf("Deliver() error = %v", err)
		}
		if hits := inert.hits.Load(); hits != 0 {
			t.Fatalf("policy-bypassing client reached the inert transport %d times", hits)
		}
		assertAcknowledged(t, f, ctx)
		if f.tel.total(metricEgress) != 1 || f.tel.total(metricRetried) != 0 || f.tel.total(metricDead) != 0 {
			t.Fatalf("egress = %d, retried = %d, dead = %d; want 1, 0, 0",
				f.tel.total(metricEgress), f.tel.total(metricRetried), f.tel.total(metricDead))
		}
		var denied []stores.AuditRecord
		for rec, err := range audit.Read(ctx, "s-acme") {
			if err != nil {
				t.Fatalf("audit read: %v", err)
			}
			if rec.Kind == stores.AuditEgressDenied {
				denied = append(denied, rec)
			}
		}
		if len(denied) != 1 || denied[0].Host != "blocked.example.test" || denied[0].Reason == "" {
			t.Fatalf("egress_denied records = %+v, want one carrying host and reason", denied)
		}
	})

	t.Run("refuses a policy bound alongside an explicit client", func(t *testing.T) {
		f := newFixture(t)
		seedFinish(t, f, "acme")
		f.sink.fail = func(types.RunNotice) error {
			t.Error("sink reached despite the conflicting construction")
			return nil
		}
		p := egressAllowAll()
		sender := webhook.New(
			func(string) (string, string, bool) {
				return "http://127.0.0.1:1/hook", "whsec_" + b64("tenant-secret"), true
			},
			egress.Client(p),
		)
		d := New(f.runs, sender, egress.Client(p), WithEgressPolicy(p), WithClock(func() time.Time { return *f.dispNow }))
		if err := d.Deliver(t.Context()); !errors.Is(err, ErrPolicyClientConflict) {
			t.Fatalf("Deliver() error = %v, want ErrPolicyClientConflict", err)
		}
		if pending, _ := f.runs.Notices(t.Context(), 10); len(pending) != 1 {
			t.Fatalf("conflict pass touched the outbox: %d notices", len(pending))
		}
	})

	t.Run("keeps each lane's client when lanes share a notifier", func(t *testing.T) {
		fA := newFixture(t)
		fB := newFixture(t)
		laneA, laneB := &okTransport{}, &okTransport{}
		sender := webhook.New(
			func(string) (string, string, bool) {
				return "http://notice.example.test/hook", "whsec_" + b64("tenant-secret"), true
			},
			nil,
		)
		seedFinish(t, fA, "acme")
		seedFinish(t, fB, "acme")
		dA := New(fA.runs, sender, &http.Client{Transport: laneA}, WithClock(func() time.Time { return *fA.dispNow }))
		dB := New(fB.runs, sender, &http.Client{Transport: laneB}, WithClock(func() time.Time { return *fB.dispNow }))
		if err := dA.Deliver(t.Context()); err != nil {
			t.Fatalf("lane A Deliver() error = %v", err)
		}
		if err := dB.Deliver(t.Context()); err != nil {
			t.Fatalf("lane B Deliver() error = %v", err)
		}
		if got := laneA.hits.Load(); got != 1 {
			t.Fatalf("lane A transport hits = %d, want 1", got)
		}
		if got := laneB.hits.Load(); got != 1 {
			t.Fatalf("lane B transport hits = %d, want 1", got)
		}
	})

	t.Run("keeps each lane's policy when lanes share a notifier", func(t *testing.T) {
		fA := newFixture(t)
		fB := newFixture(t)
		var hits atomic.Int64
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)
		sender := webhook.New(
			func(string) (string, string, bool) {
				return server.URL, "whsec_" + b64("tenant-secret"), true
			},
			nil,
		)
		allow := egressAllowAll()
		deny := types.EgressPolicy{Schemes: []string{"http"}, Allow: []string{"example.com"}}
		seedFinish(t, fA, "acme")
		seedFinish(t, fB, "acme")
		dA := New(fA.runs, sender, nil, WithEgressPolicy(allow), WithClock(func() time.Time { return *fA.dispNow }))
		dB := New(fB.runs, sender, nil, WithEgressPolicy(deny), WithClock(func() time.Time { return *fB.dispNow }))
		if err := dB.Deliver(t.Context()); err != nil {
			t.Fatalf("denied lane Deliver() error = %v", err)
		}
		if err := dA.Deliver(t.Context()); err != nil {
			t.Fatalf("allowed lane Deliver() error = %v", err)
		}
		if got := hits.Load(); got != 1 {
			t.Fatalf("allowed lane receiver hits = %d, want 1", got)
		}
	})

	t.Run("fails construction when a policy cannot bind its sink", func(t *testing.T) {
		f := newFixture(t)
		seedFinish(t, f, "acme")
		d := New(f.runs, f.sink, nil, WithEgressPolicy(egressAllowAll()), WithClock(func() time.Time { return *f.dispNow }))
		if err := d.Deliver(t.Context()); !errors.Is(err, ErrPolicyUnbound) {
			t.Fatalf("Deliver() error = %v, want ErrPolicyUnbound", err)
		}
		if pending, _ := f.runs.Notices(t.Context(), 10); len(pending) != 1 {
			t.Fatalf("unbound pass touched the outbox: %d notices", len(pending))
		}
		if got := f.sink.notices(); len(got) != 0 {
			t.Fatalf("unbound policy delivered %d notices", len(got))
		}
	})

	t.Run("refuses a non-binding sink with an explicit client", func(t *testing.T) {
		f := newFixture(t)
		seedFinish(t, f, "acme")
		inert := &inertTransport{}
		d := New(f.runs, f.sink, &http.Client{Transport: inert}, WithClock(func() time.Time { return *f.dispNow }))
		if err := d.Deliver(t.Context()); !errors.Is(err, ErrPolicyUnbound) {
			t.Fatalf("Deliver() error = %v, want ErrPolicyUnbound", err)
		}
		if pending, _ := f.runs.Notices(t.Context(), 10); len(pending) != 1 {
			t.Fatalf("unbound pass touched the outbox: %d notices", len(pending))
		}
		if got := f.sink.notices(); len(got) != 0 {
			t.Fatalf("unbound explicit client delivered %d notices", len(got))
		}
		if hits := inert.hits.Load(); hits != 0 {
			t.Fatalf("unbound explicit client reached the transport %d times", hits)
		}
	})

	t.Run("refuses a nil client binding with an explicit client", func(t *testing.T) {
		f := newFixture(t)
		seedFinish(t, f, "acme")
		sink := &nilBinderSink{inner: f.sink}
		d := New(f.runs, sink, &http.Client{Transport: &inertTransport{}}, WithClock(func() time.Time { return *f.dispNow }))
		if err := d.Deliver(t.Context()); !errors.Is(err, ErrPolicyUnbound) {
			t.Fatalf("Deliver() error = %v, want ErrPolicyUnbound", err)
		}
		if pending, _ := f.runs.Notices(t.Context(), 10); len(pending) != 1 {
			t.Fatalf("nil-binding pass touched the outbox: %d notices", len(pending))
		}
		if sink.delivered != 0 {
			t.Fatalf("nil-binding sink delivered %d notices", sink.delivered)
		}
	})
}

type nilBinderSink struct {
	inner     types.Notifier
	delivered int
}

func (s *nilBinderSink) Notify(ctx context.Context, n types.RunNotice) error {
	s.delivered++
	return s.inner.Notify(ctx, n)
}

func (s *nilBinderSink) BindClient(*http.Client) types.Notifier { return nil }
