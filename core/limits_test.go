package gohan

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestRunLimits(t *testing.T) {
	t.Run("limits.unbounded-rejected", func(t *testing.T) {
		_, err := Build(WithLimits("chat", types.RunLimits{}))
		if err == nil {
			t.Fatal("zero limits built without a preset")
		}
		if !strings.Contains(err.Error(), "chat") {
			t.Errorf("err %q does not name the flow", err)
		}
	})

	t.Run("preset-installs-table", func(t *testing.T) {
		s, err := Build(WithLimits("chat", types.InteractiveLimits))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l, ok := s.Limits("chat")
		if !ok {
			t.Fatal("preset not installed")
		}
		want := types.InteractiveLimits
		if l.MaxTurns != want.MaxTurns || l.MaxToolCalls != want.MaxToolCalls ||
			l.MaxWallClock != want.MaxWallClock || l.SoftRatio != want.SoftRatio ||
			l.MaxDepth != want.MaxDepth || l.MaxParallelChildren != want.MaxParallelChildren ||
			l.MaxParallelTools != want.MaxParallelTools || l.ConsumerStall != want.ConsumerStall {
			t.Errorf("resolved = %+v, want table %+v", l, want)
		}
	})

	t.Run("zero-field-from-preset", func(t *testing.T) {
		s, err := Build(WithLimits("chat", types.InteractiveLimits))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l, _ := s.Limits("chat")
		if l.MaxBlobBytes != 256<<20 {
			t.Errorf("MaxBlobBytes = %d, want the 256 MiB default", l.MaxBlobBytes)
		}
		if l.MaxCost != 0 || l.MaxSandboxSeconds != 0 {
			t.Errorf("unbounded fields = %g/%g, want 0/0", l.MaxCost, l.MaxSandboxSeconds)
		}
	})

	t.Run("zero-fields-take-spec-defaults", func(t *testing.T) {
		s, err := Build(WithLimits("chat", types.RunLimits{MaxDepth: 2, MaxParallelChildren: 4, MaxParallelTools: 4}))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		l, ok := s.Limits("chat")
		if !ok {
			t.Fatal("limits not installed")
		}
		if l.MaxTurns != 20 || l.MaxToolCalls != 50 || l.MaxWallClock != 10*time.Minute ||
			l.SoftRatio != 0.8 || l.MaxBlobBytes != 256<<20 {
			t.Errorf("resolved = %+v, want the documented defaults", l)
		}
	})

	t.Run("partial-set-still-refused", func(t *testing.T) {
		_, err := Build(WithLimits("agent", types.RunLimits{MaxTurns: 50}))
		if err == nil {
			t.Fatal("partially-zero limits built without a preset")
		}
		if !strings.Contains(err.Error(), "agent") {
			t.Errorf("err %q does not name the flow", err)
		}
	})

	t.Run("nonfinite-limits-refused", func(t *testing.T) {
		for _, field := range []struct {
			name string
			set  func(*types.RunLimits, float64)
		}{
			{"MaxCost", func(l *types.RunLimits, v float64) { l.MaxCost = v }},
			{"MaxSandboxSeconds", func(l *types.RunLimits, v float64) { l.MaxSandboxSeconds = v }},
			{"SoftRatio", func(l *types.RunLimits, v float64) { l.SoftRatio = v }},
		} {
			for _, value := range []struct {
				name string
				val  float64
			}{
				{"nan", math.NaN()},
				{"positive-infinity", math.Inf(1)},
				{"negative-infinity", math.Inf(-1)},
			} {
				l := types.InteractiveLimits
				field.set(&l, value.val)
				for _, config := range []struct {
					name string
					opts []Option
				}{
					{"named", []Option{WithLimits("chat", l)}},
					{"baseline", []Option{WithLimitBaseline(l), WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "chat"}})}},
				} {
					t.Run(field.name+"/"+value.name+"/"+config.name, func(t *testing.T) {
						_, err := Build(config.opts...)
						if err == nil || !strings.Contains(err.Error(), "chat") || !strings.Contains(err.Error(), field.name) {
							t.Fatalf("Build error = %v, want chat and %s", err, field.name)
						}
					})
				}
			}
		}
	})
}
