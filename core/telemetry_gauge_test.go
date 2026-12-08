package gohan

import (
	"context"
	"iter"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	stdtelemetry "github.com/victorzhuk/gohan/std/telemetry"
)

type gaugeRec struct {
	name  string
	v     float64
	attrs []types.Attr
}

// gaugeSink extends the fake with the optional gauge surface and a
// diagnostics recorder.
type gaugeSink struct {
	*fakeTelemetry
	mu     sync.Mutex
	gauges []gaugeRec
	diags  []types.ExportDiagnostic
}

func (g *gaugeSink) Gauge(_ context.Context, name string, v float64, attrs ...types.Attr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gauges = append(g.gauges, gaugeRec{name: name, v: v, attrs: attrs})
}

func (g *gaugeSink) Report(_ context.Context, d types.ExportDiagnostic) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.diags = append(g.diags, d)
}

func (g *gaugeSink) gauged() []gaugeRec {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]gaugeRec(nil), g.gauges...)
}

func (g *gaugeSink) reported() []types.ExportDiagnostic {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]types.ExportDiagnostic(nil), g.diags...)
}

// diagOnlySink carries diagnostics but no gauge surface: the bulkhead's
// observations must drop silently in front of it.
type diagOnlySink struct {
	*fakeTelemetry
	mu    sync.Mutex
	diags []types.ExportDiagnostic
}

func (d *diagOnlySink) Report(_ context.Context, diag types.ExportDiagnostic) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.diags = append(d.diags, diag)
}

func (d *diagOnlySink) reported() []types.ExportDiagnostic {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]types.ExportDiagnostic(nil), d.diags...)
}

// runBulkhead sends one text attempt through the bulkhead admission with
// port as the run's telemetry. Acquire and release each observe the
// endpoint occupancy gauge.
func runBulkhead(t *testing.T, port types.Telemetry) {
	t.Helper()
	admit := limit.Bulkhead()
	next := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hi"}, nil)
		}
	}
	ctx := types.WithTelemetry(context.Background(), port)
	for _, err := range admit(types.ModelProfile{Name: "p", MaxInFlight: 2}, "", next)(ctx, types.ModelRequest{}) {
		if err != nil {
			t.Fatalf("bulkhead attempt: %v", err)
		}
	}
}

func profileConvention() stdtelemetry.Convention {
	return stdtelemetry.Convention{Map: func(attr string) []string {
		if attr == "profile" {
			return []string{"gohan.model.profile"}
		}
		return []string{attr}
	}}
}

func gaugeAttr(t *testing.T, rec gaugeRec, key string) types.Attr {
	t.Helper()
	for _, a := range rec.attrs {
		if a.Key == key {
			return a
		}
	}
	t.Fatalf("gauge %q has no %s attr in %v", rec.name, key, rec.attrs)
	return types.Attr{}
}

func hasGaugeAttr(rec gaugeRec, key string) bool {
	for _, a := range rec.attrs {
		if a.Key == key {
			return true
		}
	}
	return false
}

func TestTelemetryGaugeForwarding(t *testing.T) {
	t.Run("telemetry.identity-wrapper-forwards-gauge", func(t *testing.T) {
		sink := &gaugeSink{fakeTelemetry: &fakeTelemetry{}}
		port := runIdentityTelemetry{inner: sink, release: "rel-9", variant: "canary"}
		runBulkhead(t, port)
		gauges := sink.gauged()
		if len(gauges) != 2 {
			t.Fatalf("gauge observations = %d, want 2, one at acquire and one at release", len(gauges))
		}
		for _, g := range gauges {
			if g.name != stdtelemetry.MetricModelInFlight {
				t.Fatalf("gauge name = %q, want %q", g.name, stdtelemetry.MetricModelInFlight)
			}
			if got := gaugeAttr(t, g, "profile").Value; got != "p" {
				t.Fatalf("profile = %v, want p", got)
			}
			if got := gaugeAttr(t, g, types.KeyRelease).Value; got != "rel-9" {
				t.Fatalf("release = %v, want rel-9", got)
			}
			if got := gaugeAttr(t, g, types.KeyVariant).Value; got != "canary" {
				t.Fatalf("variant = %v, want canary", got)
			}
		}
		port.Gauge(context.Background(), "gohan.custom", 3, types.String(types.KeyRelease, "caller"))
		gauges = sink.gauged()
		if len(gauges) != 3 {
			t.Fatalf("gauge observations = %d, want 3 after the direct call", len(gauges))
		}
		direct := gauges[2]
		var releases []string
		for _, a := range direct.attrs {
			if a.Key == types.KeyRelease {
				releases = append(releases, a.Value.(string))
			}
		}
		if len(releases) != 2 || releases[len(releases)-1] != "rel-9" {
			t.Fatalf("release attrs = %v, want caller then rel-9, identity last", releases)
		}
		if got := gaugeAttr(t, direct, types.KeyVariant).Value; got != "canary" {
			t.Fatalf("variant = %v, want canary", got)
		}
		if diags := sink.reported(); len(diags) != 0 {
			t.Fatalf("diagnostics = %v, want none", diags)
		}
	})

	t.Run("telemetry.gauge-forwarding-through-nested-wrappers", func(t *testing.T) {
		sink := &gaugeSink{fakeTelemetry: &fakeTelemetry{}}
		decorated, err := stdtelemetry.Decorate(sink, profileConvention())
		if err != nil {
			t.Fatalf("decorate: %v", err)
		}
		port := runIdentityTelemetry{inner: decorated, release: "rel-9", variant: "canary"}
		runBulkhead(t, port)
		gauges := sink.gauged()
		if len(gauges) != 2 {
			t.Fatalf("gauge observations = %d, want 2, one at acquire and one at release", len(gauges))
		}
		for _, g := range gauges {
			if got := gaugeAttr(t, g, "gohan.model.profile").Value; got != "p" {
				t.Fatalf("gohan.model.profile = %v, want p", got)
			}
			if hasGaugeAttr(g, "profile") {
				t.Fatal("plain profile key leaked past the convention")
			}
			if got := gaugeAttr(t, g, types.KeyRelease).Value; got != "rel-9" {
				t.Fatalf("release = %v, want rel-9", got)
			}
			if got := gaugeAttr(t, g, types.KeyVariant).Value; got != "canary" {
				t.Fatalf("variant = %v, want canary", got)
			}
		}
	})

	t.Run("telemetry.gauge-dropped-without-support", func(t *testing.T) {
		t.Run("direct", func(t *testing.T) {
			sink := &diagOnlySink{fakeTelemetry: &fakeTelemetry{}}
			port := runIdentityTelemetry{inner: sink, release: "rel-9", variant: "canary"}
			runBulkhead(t, port)
			if diags := sink.reported(); len(diags) != 0 {
				t.Fatalf("diagnostics = %v, want none", diags)
			}
		})

		t.Run("decorated", func(t *testing.T) {
			sink := &diagOnlySink{fakeTelemetry: &fakeTelemetry{}}
			decorated, err := stdtelemetry.Decorate(sink, profileConvention())
			if err != nil {
				t.Fatalf("decorate: %v", err)
			}
			port := runIdentityTelemetry{inner: decorated, release: "rel-9", variant: "canary"}
			runBulkhead(t, port)
			if diags := sink.reported(); len(diags) != 0 {
				t.Fatalf("diagnostics = %v, want none", diags)
			}
		})
	})
}
