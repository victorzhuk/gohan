package notify

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/egress"
	"github.com/victorzhuk/gohan/std/notify/webhook"
)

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
}
