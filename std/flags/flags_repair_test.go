package flags

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type lockProbeFlags struct {
	control *Control
	locked  bool
}

func (f *lockProbeFlags) Bool(context.Context, string, bool, types.FlagContext) (bool, types.Freshness, error) {
	if f.control.mu.TryLock() {
		f.control.mu.Unlock()
	} else {
		f.locked = true
	}
	return false, types.Freshness{EvaluatedAt: time.Now().UTC()}, nil
}

func (f *lockProbeFlags) String(context.Context, string, string, types.FlagContext) (string, types.Freshness, error) {
	return "", types.Freshness{}, nil
}

func (f *lockProbeFlags) Int(context.Context, string, int64, types.FlagContext) (int64, types.Freshness, error) {
	return 0, types.Freshness{}, nil
}

type delayedFlags struct {
	clock *time.Time
	reads map[string]func(*time.Time) (bool, types.Freshness)
}

func (f *delayedFlags) Bool(_ context.Context, key string, _ bool, _ types.FlagContext) (bool, types.Freshness, error) {
	read, ok := f.reads[key]
	if !ok {
		return false, types.Freshness{}, nil
	}
	v, fr := read(f.clock)
	return v, fr, nil
}

func (f *delayedFlags) String(context.Context, string, string, types.FlagContext) (string, types.Freshness, error) {
	return "", types.Freshness{}, nil
}

func (f *delayedFlags) Int(context.Context, string, int64, types.FlagContext) (int64, types.Freshness, error) {
	return 0, types.Freshness{}, nil
}

func TestFlagsControlRepair(t *testing.T) {
	ctx := context.Background()
	base := time.Unix(1700000000, 0)

	t.Run("kill switch wins over stale key", func(t *testing.T) {
		f := &scriptFlags{values: map[string]any{"kill": true}, at: base}
		control := &Control{
			Flags:          f,
			FC:             types.FlagContext{Session: "s1"},
			Keys:           []string{"stale", "kill"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            func() time.Time { return base },
		}
		action, reason, waiting := control.evaluate(ctx)
		if action != types.TaintDeny || waiting || !strings.Contains(reason, "kill") {
			t.Fatalf("evaluate = %v, %q, %v, want denial by kill switch", action, reason, waiting)
		}
	})

	t.Run("nil provider denies", func(t *testing.T) {
		control := &Control{Keys: []string{"kill"}}
		action, reason, waiting := control.evaluate(ctx)
		if action != types.TaintDeny || waiting || reason != "flag provider unavailable" {
			t.Fatalf("evaluate = %v, %q, %v, want unavailable provider denial", action, reason, waiting)
		}
		if action, _, _ := (&Control{}).evaluate(ctx); action != types.TaintAllow {
			t.Fatalf("no-key control = %v, want allow", action)
		}
	})

	t.Run("provider call outside lock", func(t *testing.T) {
		control := &Control{Keys: []string{"kill"}}
		probe := &lockProbeFlags{control: control}
		control.Flags = probe
		action, _, _ := control.evaluate(ctx)
		if probe.locked {
			t.Fatal("Flags.Bool ran while c.mu was held")
		}
		if action != types.TaintAllow {
			t.Fatalf("evaluate = %v, want allow", action)
		}
	})

	t.Run("slow read expires prior false flag", func(t *testing.T) {
		clock := base
		flags := &delayedFlags{
			clock: &clock,
			reads: map[string]func(*time.Time) (bool, types.Freshness){
				"prior": func(*time.Time) (bool, types.Freshness) {
					return false, types.Freshness{EvaluatedAt: base}
				},
				"slow": func(c *time.Time) (bool, types.Freshness) {
					*c = base.Add(2 * time.Minute)
					return false, types.Freshness{EvaluatedAt: *c}
				},
			},
		}
		control := &Control{
			Flags:          flags,
			Keys:           []string{"prior", "slow"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            func() time.Time { return clock },
		}
		v := control.verdict(ctx)
		if v.action != types.TaintAsk || !v.waiting {
			t.Fatalf("verdict = %+v, want control wait after prior flag expired", v)
		}
		if want := base.Add(3 * time.Minute); !v.wakeAt.Equal(want) {
			t.Fatalf("wakeAt = %v, want %v", v.wakeAt, want)
		}
	})

	t.Run("wake anchored to first stale", func(t *testing.T) {
		now := base
		f := &scriptFlags{values: map[string]any{}, at: base}
		control := &Control{
			Flags:          f,
			FC:             types.FlagContext{Session: "s1"},
			Keys:           []string{"kill"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            func() time.Time { return now },
		}
		v := control.verdict(ctx)
		if !v.waiting || v.action != types.TaintAsk {
			t.Fatalf("verdict = %+v, want control wait", v)
		}
		if want := base.Add(time.Minute); !v.wakeAt.Equal(want) {
			t.Fatalf("wakeAt = %v, want %v", v.wakeAt, want)
		}
		now = base.Add(30 * time.Second)
		control.Keys = append(control.Keys, "other")
		v = control.verdict(ctx)
		if want := base.Add(time.Minute); !v.wakeAt.Equal(want) {
			t.Fatalf("wakeAt after second stale key = %v, want %v", v.wakeAt, want)
		}
		now = base.Add(2 * time.Minute)
		v = control.verdict(ctx)
		if v.action != types.TaintDeny || v.waiting {
			t.Fatalf("verdict past wait = %+v, want denial", v)
		}
	})
}

func TestFlagsProviderRepair(t *testing.T) {
	t.Setenv("GOHAN_FLAG_REPAIR_BADBOOL", "notabool")
	t.Setenv("GOHAN_FLAG_REPAIR_BADINT", "nope")
	t.Setenv("GOHAN_FLAG_REPAIR_GOODBOOL", "true")
	t.Setenv("GOHAN_FLAG_REPAIR_GOODINT", "42")
	p := NewProvider(nil)
	if _, fr, err := p.Bool(context.Background(), "repair_badbool", false, types.FlagContext{}); err == nil || fr != (types.Freshness{}) {
		t.Fatalf("Bool parse error = %+v, %v, want zero freshness and error", fr, err)
	}
	if _, fr, err := p.Int(context.Background(), "repair_badint", 0, types.FlagContext{}); err == nil || fr != (types.Freshness{}) {
		t.Fatalf("Int parse error = %+v, %v, want zero freshness and error", fr, err)
	}
	if v, fr, err := p.Bool(context.Background(), "repair_goodbool", false, types.FlagContext{}); err != nil || !v || fr.EvaluatedAt.IsZero() || fr.FromDefault {
		t.Fatalf("Bool env value = %v, %+v, %v, want fresh value", v, fr, err)
	}
	if v, fr, err := p.Int(context.Background(), "repair_goodint", 0, types.FlagContext{}); err != nil || v != 42 || fr.EvaluatedAt.IsZero() || fr.FromDefault {
		t.Fatalf("Int env value = %v, %+v, %v, want fresh value", v, fr, err)
	}
}

func TestFlagsWatcherRepair(t *testing.T) {
	base := time.Unix(1700000000, 0)

	t.Run("resumes on deny", func(t *testing.T) {
		f := &scriptFlags{values: map[string]any{"kill": true}, at: base}
		control := &Control{
			Flags:          f,
			Keys:           []string{"kill"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            func() time.Time { return base },
		}
		resumed := false
		w := Watcher{Control: control, Interval: time.Millisecond, Resume: func(context.Context) error {
			resumed = true
			return nil
		}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := w.Run(ctx); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !resumed {
			t.Fatal("watcher did not resume on denial")
		}
	})

	t.Run("resumes on expiry", func(t *testing.T) {
		now := base
		f := &scriptFlags{values: map[string]any{}, at: base}
		control := &Control{
			Flags:          f,
			Keys:           []string{"kill"},
			FreshnessLimit: time.Minute,
			MaxControlWait: time.Minute,
			Now:            func() time.Time { return now },
		}
		if v := control.verdict(context.Background()); !v.waiting {
			t.Fatalf("initial verdict = %+v, want control wait", v)
		}
		now = base.Add(2 * time.Minute)
		resumed := false
		w := Watcher{Control: control, Interval: time.Millisecond, Resume: func(context.Context) error {
			resumed = true
			return nil
		}}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := w.Run(ctx); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !resumed {
			t.Fatal("watcher did not resume after control wait expiry")
		}
	})
}
