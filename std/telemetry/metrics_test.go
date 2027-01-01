package telemetry

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

type observation struct {
	name  string
	n     int64
	v     float64
	attrs []types.Attr
}

type recordingSink struct {
	counts   []observation
	records  []observation
	spans    []spanObservation
	spanCtxs []context.Context
}

func (s *recordingSink) StartSpan(ctx context.Context, _ string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	s.spans = append(s.spans, spanObservation{attrs: attrs})
	s.spanCtxs = append(s.spanCtxs, ctx)
	i := len(s.spans) - 1
	return ctx, func(final ...types.Attr) { s.spans[i].final = final }
}

func (s *recordingSink) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	s.counts = append(s.counts, observation{name: name, n: n, attrs: attrs})
}

func (s *recordingSink) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	s.records = append(s.records, observation{name: name, v: v, attrs: attrs})
}

type gaugeSink struct {
	recordingSink
	gauges []observation
}

func (s *gaugeSink) Gauge(_ context.Context, name string, v float64, attrs ...types.Attr) {
	s.gauges = append(s.gauges, observation{name: name, v: v, attrs: attrs})
}

type gaugeDiag struct {
	mu   sync.Mutex
	reps []types.ExportDiagnostic
}

func (d *gaugeDiag) Report(_ context.Context, diag types.ExportDiagnostic) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reps = append(d.reps, diag)
}

func (d *gaugeDiag) snapshot() []types.ExportDiagnostic {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]types.ExportDiagnostic(nil), d.reps...)
}

func findMetric(t *testing.T, obs []observation, name string) observation {
	t.Helper()
	for _, o := range obs {
		if o.name == name {
			return o
		}
	}
	t.Fatalf("no observation for %s", name)
	return observation{}
}

func attrValue(t *testing.T, attrs []types.Attr, key string) string {
	t.Helper()
	for _, a := range attrs {
		if a.Key == key {
			return a.Value.(string)
		}
	}
	t.Fatalf("no attribute %s", key)
	return ""
}

// streamTimes derives token arrival times from the scripted model's own
// recorded chunk timings, moving a fake clock instead of sleeping.
func streamTimes(t *testing.T, m *gohantest.ScriptedModel) (time.Time, []time.Time) {
	t.Helper()
	clock := gohantest.NewFakeClock()
	start := clock.Now()
	var tokens []time.Time
	for _, call := range m.Timings() {
		for _, d := range call {
			clock.Advance(d)
			tokens = append(tokens, clock.Now())
		}
	}
	if len(tokens) == 0 {
		t.Fatal("scripted model recorded no chunk timings")
	}
	return start, tokens
}

func TestTelemetryMetrics(t *testing.T) {
	ctx := context.Background()
	profile := types.ModelProfile{Name: "echo", Version: "v1"}

	t.Run("telemetry.ttft-and-tpot", func(t *testing.T) {
		turns := make([]gohantest.Turn, 5)
		for i := range turns {
			turns[i] = gohantest.Text("chunk").WithDelay(20 * time.Millisecond)
		}
		m := gohantest.NewScriptedModel(profile, turns...)
		req := types.ModelRequest{}
		for range 5 {
			for chunk, err := range m.Generate(ctx, req) {
				if err != nil {
					t.Fatalf("generate: %v", err)
				}
				_ = chunk
			}
		}
		start, tokens := streamTimes(t, m)
		if len(tokens) != 10 {
			t.Fatalf("got %d tokens, want 10", len(tokens))
		}

		sink := &recordingSink{}
		metrics, err := Build(sink, []Metric{
			{Name: MetricTTFT, Labels: []string{"release", "variant"}},
			{Name: MetricTPOT, Labels: []string{"release", "variant"}},
		}, WithRelease("r7"), WithVariant("b"))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		metrics.ObserveStream(ctx, start, tokens...)

		ttft := findMetric(t, sink.records, MetricTTFT)
		if diff := ttft.v - 20.0; diff < -0.001 || diff > 0.001 {
			t.Errorf("ttft = %v ms, want 20", ttft.v)
		}
		tpot := findMetric(t, sink.records, MetricTPOT)
		if diff := tpot.v - 20.0; diff < -0.001 || diff > 0.001 {
			t.Errorf("tpot = %v ms, want 20", tpot.v)
		}
		if got := attrValue(t, ttft.attrs, types.KeyRelease); got != "r7" {
			t.Errorf("ttft release = %q, want r7", got)
		}
		if got := attrValue(t, tpot.attrs, types.KeyVariant); got != "b" {
			t.Errorf("tpot variant = %q, want b", got)
		}
	})

	t.Run("telemetry.loop-detection", func(t *testing.T) {
		sink := &recordingSink{}
		metrics := mustBuild(t, sink)
		detector := NewLoopDetector(metrics, 3)
		args := `{"q":"gohan"}`
		for range 4 {
			detector.Observe(ctx, "search", args)
		}
		if len(sink.counts) != 1 {
			t.Fatalf("got %d counts, want 1", len(sink.counts))
		}
		c := sink.counts[0]
		if c.name != MetricLoopDetected || c.n != 1 {
			t.Errorf("count = %s %d, want %s 1", c.name, c.n, MetricLoopDetected)
		}
		if got := attrValue(t, c.attrs, "tool"); got != "search" {
			t.Errorf("tool label = %q, want search", got)
		}
	})

	t.Run("unregistered gauge emits and reports nothing", func(t *testing.T) {
		diags := &gaugeDiag{}
		gsink := &gaugeSink{}
		metrics, err := Build(gsink, []Metric{
			{Name: MetricModelInFlight, Labels: []string{"profile"}},
		}, WithDiagnostics(diags))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		metrics.Gauge(ctx, MetricModelInFlight, 1)
		if len(gsink.gauges) != 1 {
			t.Fatalf("registered gauge emitted %d observations, want 1", len(gsink.gauges))
		}
		metrics.Gauge(ctx, "gohan.unregistered", 1)
		if len(gsink.gauges) != 1 {
			t.Errorf("unregistered gauge emitted; total %d, want 1", len(gsink.gauges))
		}
		plain := &recordingSink{}
		metrics, err = Build(plain, nil, WithDiagnostics(diags))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		metrics.Gauge(ctx, MetricModelInFlight, 1)
		if len(diags.snapshot()) != 0 {
			t.Errorf("unregistered gauge reported %d diagnostics", len(diags.snapshot()))
		}
	})

	t.Run("telemetry.forbidden-label", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: "gohan.feedback", Labels: []string{"name", "session_id"}},
		})
		if err == nil {
			t.Fatal("Build accepted a session_id label")
		}
		for _, want := range []string{"gohan.feedback", "session_id"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not name %s", err, want)
			}
		}
	})

	t.Run("memoryEvictedRegistration", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: MetricMemoryEvicted, Labels: []string{"tenant"}},
		})
		if err == nil {
			t.Fatal("Build admitted tenant without WithTenantLabel")
		}
		if _, err := Build(&recordingSink{}, []Metric{
			{Name: MetricMemoryEvicted, Labels: []string{"tenant"}},
		}, WithTenantLabel()); err != nil {
			t.Fatalf("Build refused tenant with the option: %v", err)
		}
	})

	t.Run("memoryWriteDeniedRegistration", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: MetricMemoryWriteDeny, Labels: []string{"tenant"}},
		})
		if err == nil {
			t.Fatal("Build admitted tenant without WithTenantLabel")
		}
		if _, err := Build(&recordingSink{}, []Metric{
			{Name: MetricMemoryWriteDeny, Labels: []string{"tenant"}},
		}, WithTenantLabel()); err != nil {
			t.Fatalf("Build refused tenant with the option: %v", err)
		}
	})

	t.Run("lifecycleMetricRegistration", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: MetricModelSunsetWarning, Labels: []string{"profile"}},
			{Name: MetricModelDeprecatedCalls, Labels: []string{"profile"}},
			{Name: MetricModelDeprecatedRouted, Labels: []string{"profile", "successor"}},
			{Name: MetricCostPerRun, Labels: []string{"flow"}},
		})
		if err != nil {
			t.Fatalf("Build refused the lifecycle metrics: %v", err)
		}
	})

	t.Run("costPerRunDropsIdentityLabels", func(t *testing.T) {
		sink := &recordingSink{}
		metrics, err := Build(sink, []Metric{
			{Name: MetricCostPerRun, Labels: []string{"flow"}},
		}, WithRelease("r7"))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		metrics.Record(ctx, MetricCostPerRun, 0.25,
			types.String(types.KeyFlow, "chat"),
			types.String(types.KeyRunID, "r-1"),
			types.String("feature", "search"))
		if len(sink.records) != 1 {
			t.Fatalf("got %d records, want 1", len(sink.records))
		}
		rec := sink.records[0]
		if rec.name != MetricCostPerRun {
			t.Errorf("record = %s, want %s", rec.name, MetricCostPerRun)
		}
		for _, a := range rec.attrs {
			if a.Key != types.KeyRelease && a.Key != "flow" {
				t.Errorf("emission carries label %q outside the registration", a.Key)
			}
			if v, ok := a.Value.(string); ok && strings.Contains(v, "search") {
				t.Errorf("emission carries a cost tag value in %q", a.Key)
			}
		}
	})

	t.Run("repeat below threshold not counted", func(t *testing.T) {
		sink := &recordingSink{}
		metrics := mustBuild(t, sink)
		detector := NewLoopDetector(metrics, 3)
		args := `{"q":"gohan"}`
		for range 3 {
			detector.Observe(ctx, "search", args)
		}
		if len(sink.counts) != 0 {
			t.Errorf("got %d counts, want 0 below threshold", len(sink.counts))
		}
	})

	t.Run("allowlist admits permitted label", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: "gohan.tool.calls", Labels: []string{"name", "flow", "release", "variant"}},
		}, WithRelease("r7"))
		if err != nil {
			t.Errorf("Build refused permitted labels: %v", err)
		}
	})

	t.Run("providerUnsupportedRegistration", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: MetricToolUnsupported, Labels: []string{"tool"}},
		}, WithRelease("r7"))
		if err != nil {
			t.Fatalf("Build refused the tool label: %v", err)
		}
	})
}

func mustBuild(t *testing.T, sink *recordingSink) *Metrics {
	t.Helper()
	metrics, err := Build(sink, []Metric{
		{Name: MetricLoopDetected, Labels: []string{"tool", "release", "variant"}},
	}, WithRelease("r7"), WithVariant("b"))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return metrics
}

func TestDefaultMetricsSkillRegistrations(t *testing.T) {
	tests := []struct {
		name     string
		constant string
		labels   []string
	}{
		{"gohan.skill.loaded", MetricSkillLoaded, []string{"name"}},
		{"gohan.skill.rejected", MetricSkillRejected, []string{"reason"}},
		{"gohan.skill.resource_reads", MetricSkillResourceReads, nil},
		{"gohan.tool.manifest_drift", MetricToolManifestDrift, []string{"source"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.constant != tc.name {
				t.Fatalf("metric name = %q, want %q", tc.constant, tc.name)
			}
			var found *Metric
			for i := range DefaultMetrics {
				if DefaultMetrics[i].Name == tc.name {
					found = &DefaultMetrics[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("DefaultMetrics has no %q registration", tc.name)
			}
			if !slices.Equal(found.Labels, tc.labels) {
				t.Fatalf("%s labels = %v, want %v", tc.name, found.Labels, tc.labels)
			}
		})
	}
	if _, err := Build(&recordingSink{}, DefaultMetrics); err != nil {
		t.Fatalf("Build refused DefaultMetrics: %v", err)
	}
}

func TestDefaultMetricsHedgeRegistrations(t *testing.T) {
	tests := []struct {
		name     string
		constant string
		labels   []string
	}{
		{"gohan.hedge.fired", MetricHedgeFired, []string{"target"}},
		{"gohan.hedge.won", MetricHedgeWon, []string{"target"}},
		{"gohan.model.failover", MetricModelFailover, []string{"class", "target"}},
	}
	for _, tc := range tests {
		if tc.constant != tc.name {
			t.Fatalf("metric name = %q, want %q", tc.constant, tc.name)
		}
		var found *Metric
		for i := range DefaultMetrics {
			if DefaultMetrics[i].Name == tc.name {
				found = &DefaultMetrics[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("DefaultMetrics has no %q registration", tc.name)
		}
		if !slices.Equal(found.Labels, tc.labels) {
			t.Fatalf("%s labels = %v, want %v", tc.name, found.Labels, tc.labels)
		}
	}
}

func TestMetricLabelAllowlistParity(t *testing.T) {
	t.Run("chains.metric-labels-aligned", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: "gohan.hedge.fired", Labels: []string{"target"}},
			{Name: "gohan.hedge.won", Labels: []string{"target"}},
			{Name: "gohan.model.failover", Labels: []string{"class", "target"}},
		})
		if err != nil {
			t.Fatalf("Build refused aligned hedge/failover labels: %v", err)
		}
		if _, err := Build(&recordingSink{}, []Metric{
			{Name: "gohan.hedge.fired", Labels: []string{"endpoint"}},
		}); err == nil {
			t.Fatal("Build accepted unallowlisted endpoint label")
		}
	})

	t.Run("telemetry.label-allowlist-aligned", func(t *testing.T) {
		_, err := Build(&recordingSink{}, []Metric{
			{Name: MetricModelDeprecatedRouted, Labels: []string{"profile", "successor"}},
			{Name: "gohan.hedge.fired", Labels: []string{"target"}},
			{Name: "gohan.hedge.won", Labels: []string{"target"}},
			{Name: "gohan.model.failover", Labels: []string{"class", "target"}},
		})
		if err != nil {
			t.Fatalf("Build refused successor/target labels: %v", err)
		}
		if _, err := Build(&recordingSink{}, []Metric{
			{Name: MetricModelDeprecatedRouted, Labels: []string{"session_id"}},
		}); err == nil {
			t.Fatal("Build accepted forbidden session_id label")
		}
	})

	t.Run("telemetry.cache-hit-version-label", func(t *testing.T) {
		sink := &recordingSink{}
		metrics, err := Build(sink, []Metric{
			{Name: MetricCacheHit, Labels: []string{"version"}},
		})
		if err != nil {
			t.Fatalf("Build refused version on cache-hit metric: %v", err)
		}
		metrics.Count(t.Context(), MetricCacheHit, 1, types.Attr{Key: "version", Value: "profile-v7"})
		if len(sink.counts) != 1 {
			t.Fatalf("cache-hit emissions = %d, want 1", len(sink.counts))
		}
		if got := attrValue(t, sink.counts[0].attrs, "version"); got != "profile-v7" {
			t.Fatalf("version label = %q, want profile-v7", got)
		}
		if _, err := Build(&recordingSink{}, []Metric{
			{Name: MetricLoopDetected, Labels: []string{"version"}},
		}); err == nil {
			t.Fatal("Build admitted version on a non-cache-hit metric")
		} else if !strings.Contains(err.Error(), MetricLoopDetected) || !strings.Contains(err.Error(), "version") {
			t.Fatalf("rejection error %q does not name metric and version label", err)
		}
	})
}
