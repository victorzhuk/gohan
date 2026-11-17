package telemetry

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type fakePromptSource struct {
	mu      sync.Mutex
	fetches int
	prompt  types.Prompt
	err     error
}

func (s *fakePromptSource) Prompt(_ context.Context, name, label string) (types.Prompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fetches++
	if s.err != nil {
		return types.Prompt{}, s.err
	}
	p := s.prompt
	if p.Name == "" {
		p.Name = name
	}
	if p.Label == "" {
		p.Label = label
	}
	return p, nil
}

func (s *fakePromptSource) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakePromptSource) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetches
}

type errSelector struct{}

func (errSelector) Decide(context.Context, string) (types.Decision[string], error) {
	return types.Decision[string]{}, errors.New("selector down")
}

func TestPromptResolver(t *testing.T) {
	t.Run("ttl expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			src := &fakePromptSource{prompt: types.Prompt{Name: "assist", Label: "production", Version: "7", Text: "resolved"}}
			res, err := NewPromptResolver(src, map[string]string{"assist": "embedded"}, nil)
			if err != nil {
				t.Fatalf("NewPromptResolver: %v", err)
			}
			ctx := t.Context()
			for i := range 2 {
				if _, err := res.Prompt(ctx, "assist", "production"); err != nil {
					t.Fatalf("resolve %d: %v", i, err)
				}
			}
			if got := src.calls(); got != 1 {
				t.Fatalf("fetches within ttl = %d, want 1", got)
			}
			synctest.Sleep(5*time.Minute + time.Second)
			if _, err := res.Prompt(ctx, "assist", "production"); err != nil {
				t.Fatalf("resolve after ttl: %v", err)
			}
			if got := src.calls(); got != 2 {
				t.Fatalf("fetches after ttl = %d, want 2", got)
			}
		})
	})

	t.Run("sticky selection", func(t *testing.T) {
		src := &fakePromptSource{prompt: types.Prompt{Version: "7", Text: "resolved"}}
		res, err := NewPromptResolver(src, map[string]string{"assist": "embedded"}, nil, WithPromptVariants("assist", "a", "b"))
		if err != nil {
			t.Fatalf("NewPromptResolver: %v", err)
		}
		single := types.WithRunInfo(t.Context(), types.RunInfo{SessionID: "s1"})
		var first string
		for i := range 10 {
			p, err := res.Prompt(single, "assist", "")
			if err != nil {
				t.Fatalf("resolve %d: %v", i, err)
			}
			if i == 0 {
				first = p.Label
				continue
			}
			if p.Label != first {
				t.Fatalf("label drifted: %q then %q", first, p.Label)
			}
		}
		if first == "" {
			t.Fatal("label empty")
		}
		seen := map[string]bool{}
		for i := range 64 {
			ctx := types.WithRunInfo(t.Context(), types.RunInfo{SessionID: fmt.Sprintf("s-%d", i)})
			p, err := res.Prompt(ctx, "assist", "")
			if err != nil {
				t.Fatalf("resolve session %d: %v", i, err)
			}
			if p.Label != "a" && p.Label != "b" {
				t.Fatalf("label %q outside declared variants", p.Label)
			}
			seen[p.Label] = true
		}
		if len(seen) != 2 {
			t.Fatalf("labels seen %v, want both variants", seen)
		}
	})

	t.Run("stale on outage", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sink := &recordingSink{}
			src := &fakePromptSource{prompt: types.Prompt{Name: "assist", Label: "production", Version: "7", Text: "resolved"}}
			res, err := NewPromptResolver(src, map[string]string{"assist": "embedded"}, sink)
			if err != nil {
				t.Fatalf("NewPromptResolver: %v", err)
			}
			ctx := t.Context()
			if _, err := res.Prompt(ctx, "assist", "production"); err != nil {
				t.Fatalf("first resolve: %v", err)
			}
			synctest.Sleep(6 * time.Minute)
			src.setErr(errors.New("source down"))
			p, err := res.Prompt(ctx, "assist", "production")
			if err != nil {
				t.Fatalf("stale resolve: %v", err)
			}
			if p.Version != "7" || p.Text != "resolved" {
				t.Fatalf("stale entry not served: %+v", p)
			}
			if got := src.calls(); got != 2 {
				t.Fatalf("fetches = %d, want 2", got)
			}
			if len(sink.counts) != 0 {
				t.Fatalf("fallback metric emitted on stale serve: %v", sink.counts)
			}
		})
	})

	t.Run("fallback never cached", func(t *testing.T) {
		sink := &recordingSink{}
		src := &fakePromptSource{}
		src.setErr(errors.New("source down"))
		res, err := NewPromptResolver(src, map[string]string{"assist": "embedded"}, sink)
		if err != nil {
			t.Fatalf("NewPromptResolver: %v", err)
		}
		ctx := t.Context()
		p, err := res.Prompt(ctx, "assist", "production")
		if err != nil {
			t.Fatalf("fallback resolve: %v", err)
		}
		if p.Name != "assist" || p.Label != "production" || p.Version != "fallback" || p.Text != "embedded" {
			t.Fatalf("fallback prompt = %+v", p)
		}
		if got := findMetric(t, sink.counts, MetricPromptFallback); got.n != 1 {
			t.Fatalf("fallback count = %d, want 1", got.n)
		}
		src.prompt = types.Prompt{Name: "assist", Label: "production", Version: "9", Text: "live"}
		src.setErr(nil)
		p, err = res.Prompt(ctx, "assist", "production")
		if err != nil {
			t.Fatalf("recovered resolve: %v", err)
		}
		if p.Version != "9" || p.Text != "live" {
			t.Fatalf("live prompt not served: %+v", p)
		}
		if got := src.calls(); got != 2 {
			t.Fatalf("fetches after recovery = %d, want 2 (fallback was cached)", got)
		}
		p, err = res.Prompt(ctx, "assist", "production")
		if err != nil {
			t.Fatalf("cached resolve: %v", err)
		}
		if p.Version != "9" {
			t.Fatalf("live entry not cached: %+v", p)
		}
		if got := src.calls(); got != 2 {
			t.Fatalf("fetches after cache = %d, want 2", got)
		}
		if got := len(sink.counts); got != 1 {
			t.Fatalf("fallback emissions = %d, want 1", got)
		}
	})

	t.Run("construction errors", func(t *testing.T) {
		src := &fakePromptSource{}
		good := map[string]string{"assist": "embedded"}
		cases := []struct {
			name string
			src  types.PromptSource
			fb   map[string]string
			opts []PromptResolverOption
		}{
			{"nil source", nil, good, nil},
			{"nil fallbacks", src, nil, nil},
			{"empty fallbacks", src, map[string]string{}, nil},
			{"empty fallback text", src, map[string]string{"assist": ""}, nil},
			{"zero ttl", src, good, []PromptResolverOption{WithPromptTTL(0)}},
			{"negative ttl", src, good, []PromptResolverOption{WithPromptTTL(-time.Second)}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := NewPromptResolver(tc.src, tc.fb, nil, tc.opts...); err == nil {
					t.Fatal("construction succeeded, want error")
				}
			})
		}
	})

	t.Run("unknown name", func(t *testing.T) {
		res, err := NewPromptResolver(&fakePromptSource{}, map[string]string{"assist": "embedded"}, nil)
		if err != nil {
			t.Fatalf("NewPromptResolver: %v", err)
		}
		if _, err := res.Prompt(t.Context(), "other", "production"); err == nil {
			t.Fatal("unknown prompt resolved, want error")
		}
	})

	t.Run("selector error takes fallback", func(t *testing.T) {
		sink := &recordingSink{}
		res, err := NewPromptResolver(&fakePromptSource{}, map[string]string{"assist": "embedded"}, sink,
			WithPromptVariants("assist", "a", "b"), WithPromptSelector(errSelector{}))
		if err != nil {
			t.Fatalf("NewPromptResolver: %v", err)
		}
		ctx := types.WithRunInfo(t.Context(), types.RunInfo{SessionID: "s1"})
		p, err := res.Prompt(ctx, "assist", "")
		if err != nil {
			t.Fatalf("fallback resolve: %v", err)
		}
		if p.Version != "fallback" || p.Text != "embedded" {
			t.Fatalf("fallback prompt = %+v", p)
		}
		if p.Label != "" {
			t.Fatalf("label = %q, want empty on selector failure", p.Label)
		}
		if got := findMetric(t, sink.counts, MetricPromptFallback); got.n != 1 {
			t.Fatalf("fallback count = %d, want 1", got.n)
		}
	})
}

func TestPromptFallbackMetric(t *testing.T) {
	sink := &recordingSink{}
	met, err := Build(sink, DefaultMetrics)
	if err != nil {
		t.Fatalf("Build refused DefaultMetrics: %v", err)
	}
	src := &fakePromptSource{}
	src.setErr(errors.New("source down"))
	res, err := NewPromptResolver(src, map[string]string{"assist": "embedded"}, met)
	if err != nil {
		t.Fatalf("NewPromptResolver: %v", err)
	}
	ctx := types.WithRunInfo(t.Context(), types.RunInfo{Flow: "chat", SessionID: "s1"})
	if _, err := res.Prompt(ctx, "assist", "production"); err != nil {
		t.Fatalf("fallback resolve: %v", err)
	}
	obs := findMetric(t, sink.counts, MetricPromptFallback)
	if obs.n != 1 {
		t.Fatalf("count = %d, want 1", obs.n)
	}
	if got := attrValue(t, obs.attrs, "name"); got != "assist" {
		t.Fatalf("name label = %q, want assist", got)
	}
	if got := attrValue(t, obs.attrs, "flow"); got != "chat" {
		t.Fatalf("flow label = %q, want chat", got)
	}
}
