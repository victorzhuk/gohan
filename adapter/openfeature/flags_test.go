package openfeature

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/open-feature/go-sdk/openfeature"
	memprovider "github.com/open-feature/go-sdk/openfeature/memprovider"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/flags"
)

// fakeClock is the mutable test clock shared by the adapter and the
// live-control wait.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// evaluationRecorder records the flattened contexts the provider saw.
type evaluationRecorder struct {
	mu   sync.Mutex
	ctxs []sdk.FlattenedContext
}

func (r *evaluationRecorder) record(flatCtx sdk.FlattenedContext) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ctxs = append(r.ctxs, flatCtx)
}

func (r *evaluationRecorder) assertEvalContext(t *testing.T, fc types.FlagContext) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ctxs) == 0 {
		t.Fatal("provider received no evaluated flags")
	}
	for _, flatCtx := range r.ctxs {
		if key, _ := flatCtx[sdk.TargetingKey].(string); key != fc.Session {
			t.Fatalf("targeting key = %v, want the session %q", key, fc.Session)
		}
		for attr, want := range map[string]string{
			"tenant":  fc.Tenant,
			"subject": fc.Subject,
			"flow":    fc.Flow,
		} {
			if got, _ := flatCtx[attr].(string); got != want {
				t.Fatalf("attribute %s = %q, want %q", attr, got, want)
			}
		}
	}
}

// flagWithReason builds a flag whose evaluator answers value with the
// given reason and feeds every received context to sink.
func flagWithReason(key string, value any, reason sdk.Reason, sink func(sdk.FlattenedContext)) memprovider.InMemoryFlag {
	eval := func(flag memprovider.InMemoryFlag, flatCtx sdk.FlattenedContext) (any, sdk.ProviderResolutionDetail) {
		if sink != nil {
			sink(flatCtx)
		}
		return flag.Variants["on"], sdk.ProviderResolutionDetail{Reason: reason, Variant: "on"}
	}
	return memprovider.InMemoryFlag{
		Key:              key,
		State:            memprovider.Enabled,
		DefaultVariant:   "on",
		Variants:         map[string]any{"on": value},
		ContextEvaluator: &eval,
	}
}

// staticFlag builds a flag without an evaluator: the provider answers the
// default variant with a STATIC reason.
func staticFlag(key string, value any) memprovider.InMemoryFlag {
	return memprovider.InMemoryFlag{
		Key:            key,
		State:          memprovider.Enabled,
		DefaultVariant: "on",
		Variants:       map[string]any{"on": value},
	}
}

// outageFlag builds a flag whose evaluator reports an unavailable
// provider: the SDK falls back to the caller default with an error.
func outageFlag(key string, fallback any) memprovider.InMemoryFlag {
	eval := func(memprovider.InMemoryFlag, sdk.FlattenedContext) (any, sdk.ProviderResolutionDetail) {
		return fallback, sdk.ProviderResolutionDetail{
			Reason:          sdk.ErrorReason,
			ResolutionError: sdk.NewGeneralResolutionError("provider unavailable"),
		}
	}
	return memprovider.InMemoryFlag{
		Key:              key,
		State:            memprovider.Enabled,
		DefaultVariant:   "on",
		Variants:         map[string]any{"on": fallback},
		ContextEvaluator: &eval,
	}
}

func mustRegister(t *testing.T, domain string, provider *memprovider.InMemoryProvider) {
	t.Helper()
	if err := sdk.SetNamedProviderAndWait(domain, provider); err != nil {
		t.Fatalf("register provider %s: %v", domain, err)
	}
}

// checkFreshness asserts one freshness mapping. A nil wantStamp demands
// the zero time; otherwise the stamp must equal the adapter clock.
func checkFreshness(t *testing.T, name string, err error, fr types.Freshness, wantDefault bool, wantStamp *time.Time) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: err = %v, want nil", name, err)
	}
	if fr.FromDefault != wantDefault {
		t.Fatalf("%s: FromDefault = %v, want %v", name, fr.FromDefault, wantDefault)
	}
	if wantStamp == nil {
		if !fr.EvaluatedAt.IsZero() {
			t.Fatalf("%s: EvaluatedAt = %v, want the zero time", name, fr.EvaluatedAt)
		}
		return
	}
	if !fr.EvaluatedAt.Equal(*wantStamp) {
		t.Fatalf("%s: EvaluatedAt = %v, want %v", name, fr.EvaluatedAt, *wantStamp)
	}
}

// reasonCase pins one reason class: value is the provider answer, def the
// caller default, fresh demands FromDefault false and stamped demands the
// adapter stamp instead of the zero time.
type reasonCase struct {
	name    string
	value   any
	def     any
	reason  sdk.Reason
	static  bool
	fresh   bool
	stamped bool
}

// allowDecider lets every gated call through: the gate alone must decide
// through the live control.
type allowDecider struct{}

func (allowDecider) Decide(context.Context, *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

func TestFlagsBridge(t *testing.T) {
	t.Run("flags.openfeature-freshness", func(t *testing.T) {
		stamp := time.Date(2026, 3, 14, 9, 26, 53, 123456789, time.UTC)
		fc := types.FlagContext{Tenant: "acme", Subject: "user-1", Session: "session-1", Flow: "checkout"}
		rec := &evaluationRecorder{}

		matrices := []struct {
			prefix string
			cases  []reasonCase
		}{
			{"bool", []reasonCase{
				{name: "targeting-match", value: true, def: false, reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "targeting-match-default", value: false, def: false, reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "default-reason", value: false, def: false, reason: sdk.DefaultReason, stamped: true},
				{name: "static", value: false, def: false, static: true, stamped: true},
				{name: "error-reason", value: false, def: false, reason: sdk.ErrorReason},
			}},
			{"string", []reasonCase{
				{name: "targeting-match", value: "beta", def: "stable", reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "targeting-match-default", value: "stable", def: "stable", reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "default-reason", value: "stable", def: "stable", reason: sdk.DefaultReason, stamped: true},
				{name: "static", value: "stable", def: "stable", static: true, stamped: true},
				{name: "error-reason", value: "stable", def: "stable", reason: sdk.ErrorReason},
			}},
			{"int", []reasonCase{
				{name: "targeting-match", value: int64(7), def: int64(0), reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "targeting-match-default", value: int64(0), def: int64(0), reason: sdk.TargetingMatchReason, fresh: true, stamped: true},
				{name: "default-reason", value: int64(0), def: int64(0), reason: sdk.DefaultReason, stamped: true},
				{name: "static", value: int64(0), def: int64(0), static: true, stamped: true},
				{name: "error-reason", value: int64(0), def: int64(0), reason: sdk.ErrorReason},
			}},
		}

		providerFlags := make(map[string]memprovider.InMemoryFlag, len(matrices)*5)
		for _, m := range matrices {
			for _, tc := range m.cases {
				key := m.prefix + "-" + tc.name
				if tc.static {
					providerFlags[key] = staticFlag(key, tc.value)
					continue
				}
				providerFlags[key] = flagWithReason(key, tc.value, tc.reason, rec.record)
			}
		}
		const domain = "gohan-openfeature-freshness"
		mustRegister(t, domain, memprovider.NewInMemoryProvider(providerFlags))
		adapter := New(sdk.NewClient(domain), WithClock(func() time.Time { return stamp }))

		for _, m := range matrices {
			var eval func(key string, def any) (any, types.Freshness, error)
			switch m.prefix {
			case "bool":
				eval = func(key string, def any) (any, types.Freshness, error) {
					v, fr, err := adapter.Bool(t.Context(), key, def.(bool), fc)
					return v, fr, err
				}
			case "string":
				eval = func(key string, def any) (any, types.Freshness, error) {
					v, fr, err := adapter.String(t.Context(), key, def.(string), fc)
					return v, fr, err
				}
			case "int":
				eval = func(key string, def any) (any, types.Freshness, error) {
					v, fr, err := adapter.Int(t.Context(), key, def.(int64), fc)
					return v, fr, err
				}
			}
			for _, tc := range m.cases {
				key := m.prefix + "-" + tc.name
				got, fr, err := eval(key, tc.def)
				if got != tc.value {
					t.Fatalf("%s: value = %v, want %v", key, got, tc.value)
				}
				var wantStamp *time.Time
				if tc.stamped {
					s := stamp
					wantStamp = &s
				}
				checkFreshness(t, key, err, fr, !tc.fresh, wantStamp)
			}
		}
		rec.assertEvalContext(t, fc)
	})

	t.Run("flags.openfeature-default-suspends", func(t *testing.T) {
		base := time.Date(2026, 3, 14, 9, 26, 53, 0, time.UTC)
		clock := &fakeClock{now: base}
		fc := types.FlagContext{Tenant: "acme", Subject: "user-1", Session: "session-9", Flow: "refunds"}

		const domain = "gohan-openfeature-suspends"
		provider := memprovider.NewInMemoryProvider(map[string]memprovider.InMemoryFlag{
			"kill": outageFlag("kill", false),
		})
		mustRegister(t, domain, provider)
		adapter := New(sdk.NewClient(domain), WithClock(clock.Now))

		control := &flags.Control{
			Flags:          adapter,
			FC:             fc,
			Keys:           []string{"kill"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            clock.Now,
		}
		spec := types.ToolSpec{Name: "charge", Effect: types.SideEffect}
		var ran int
		gate := permission.Gate(allowDecider{},
			permission.WithSpecLookup(func(string) (types.ToolSpec, bool) { return spec, true }),
			permission.WithRunInfo(func(context.Context) types.RunInfo {
				return types.RunInfo{Flow: "refunds", Principal: types.Principal{Subject: "user-1", Tenant: "acme"}}
			}),
			permission.WithControlWait(time.Minute),
			permission.WithLiveControl(control.Check),
		)
		invoke := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			ran++
			return types.ToolResult{}, nil
		})

		res, err := invoke(t.Context(), types.ToolUse{ID: "c1", Name: spec.Name})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Reason != types.AwaitingControl {
			t.Fatalf("err = %v, want the outage to suspend with AwaitingControl", err)
		}
		if ran != 0 {
			t.Fatalf("ran = %d, want the suspended call to stop before the tool", ran)
		}

		v, fr, ferr := adapter.Bool(t.Context(), "kill", false, fc)
		if ferr != nil || v != false || !fr.FromDefault || !fr.EvaluatedAt.IsZero() {
			t.Fatalf("fallback = %v/%+v, err %v; want defaulted with the zero stamp", v, fr, ferr)
		}

		provider.UpdateFlags(map[string]memprovider.InMemoryFlag{
			"kill": flagWithReason("kill", false, sdk.TargetingMatchReason, nil),
		})
		if _, err := invoke(t.Context(), types.ToolUse{ID: "c2", Name: spec.Name}); err != nil {
			t.Fatalf("err = %v, want the fresh state to resume the tool", err)
		}
		if ran != 1 {
			t.Fatalf("ran = %d, want the resumed call to reach the tool", ran)
		}

		provider.UpdateFlags(map[string]memprovider.InMemoryFlag{
			"kill": outageFlag("kill", false),
		})
		if _, err := invoke(t.Context(), types.ToolUse{ID: "c3", Name: spec.Name}); !errors.As(err, &susp) || susp.Reason != types.AwaitingControl {
			t.Fatalf("err = %v, want the second outage to suspend before the wait expires", err)
		}

		clock.Advance(2 * time.Minute)
		res, err = invoke(t.Context(), types.ToolUse{ID: "c4", Name: spec.Name})
		if err != nil {
			t.Fatalf("err = %v, want the expired wait to deny without an error", err)
		}
		if res.Outcome != types.Failed || res.Error == nil || res.Error.Kind != types.Permanent {
			t.Fatalf("result = %+v, want Failed with a Permanent error", res)
		}
		if ran != 1 {
			t.Fatalf("ran = %d, want the denied call to stop before the tool", ran)
		}
	})
}

func TestFrozenSnapshotStableDuringOutage(t *testing.T) {
	fc := types.FlagContext{Tenant: "acme", Subject: "user-1", Session: "session-3", Flow: "excursions"}

	const domain = "gohan-openfeature-snapshot"
	provider := memprovider.NewInMemoryProvider(map[string]memprovider.InMemoryFlag{
		"kill": flagWithReason("kill", true, sdk.TargetingMatchReason, nil),
	})
	mustRegister(t, domain, provider)
	adapter := New(sdk.NewClient(domain))

	snap, err := gohan.SnapshotFlags(t.Context(), adapter, fc, map[string]any{"kill": false})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap["kill"] != true {
		t.Fatalf("snapshot kill = %v, want the provider value", snap["kill"])
	}

	provider.UpdateFlags(map[string]memprovider.InMemoryFlag{
		"kill": outageFlag("kill", false),
	})
	if snap["kill"] != true {
		t.Fatalf("snapshot kill = %v, want the recorded snapshot to survive the outage", snap["kill"])
	}
	v, fr, err := adapter.Bool(t.Context(), "kill", false, fc)
	if err != nil || v != false || !fr.FromDefault || !fr.EvaluatedAt.IsZero() {
		t.Fatalf("live = %v/%+v, err %v; want defaulted fallback during the outage", v, fr, err)
	}
}

func TestConcurrentEvaluations(t *testing.T) {
	const domain = "gohan-openfeature-concurrent"
	provider := memprovider.NewInMemoryProvider(map[string]memprovider.InMemoryFlag{
		"gate-bool":   flagWithReason("gate-bool", true, sdk.TargetingMatchReason, nil),
		"gate-string": flagWithReason("gate-string", "beta", sdk.TargetingMatchReason, nil),
		"gate-int":    flagWithReason("gate-int", int64(7), sdk.TargetingMatchReason, nil),
	})
	mustRegister(t, domain, provider)
	adapter := New(sdk.NewClient(domain))
	fc := types.FlagContext{Session: "session-race"}

	const evaluators = 32
	const perEvaluator = 16
	var wg sync.WaitGroup
	var failed atomic.Bool
	fail := func(format string, args ...any) {
		if failed.CompareAndSwap(false, true) {
			t.Errorf(format, args...)
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 16 {
			if i%2 == 0 {
				provider.UpdateFlags(map[string]memprovider.InMemoryFlag{
					"gate-bool":   staticFlag("gate-bool", true),
					"gate-string": staticFlag("gate-string", "beta"),
					"gate-int":    staticFlag("gate-int", int64(7)),
				})
				continue
			}
			provider.UpdateFlags(map[string]memprovider.InMemoryFlag{
				"gate-bool":   flagWithReason("gate-bool", true, sdk.TargetingMatchReason, nil),
				"gate-string": flagWithReason("gate-string", "beta", sdk.TargetingMatchReason, nil),
				"gate-int":    flagWithReason("gate-int", int64(7), sdk.TargetingMatchReason, nil),
			})
		}
	}()

	for n := range evaluators {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perEvaluator {
				var err error
				switch n % 3 {
				case 0:
					_, _, err = adapter.Bool(t.Context(), "gate-bool", false, fc)
				case 1:
					_, _, err = adapter.String(t.Context(), "gate-string", "", fc)
				default:
					_, _, err = adapter.Int(t.Context(), "gate-int", 0, fc)
				}
				if err != nil {
					fail("evaluation err = %v, want nil", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	<-done
	if failed.Load() {
		t.Fatal("concurrent evaluations failed")
	}
}
