package std_test

import (
	"context"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/outputs"
)

func TestToolDefaults(t *testing.T) {
	t.Run("defaults-field-values", func(t *testing.T) {
		want := std.ToolDefaults{
			ReadOnlyTimeout:   10 * time.Second,
			IdempotentTimeout: 30 * time.Second,
			SideEffectTimeout: 60 * time.Second,
			MaxOutput:         64 << 10,
		}
		if std.DefaultToolDefaults != want {
			t.Fatalf("DefaultToolDefaults = %+v, want %+v", std.DefaultToolDefaults, want)
		}
	})

	t.Run("timeout-by-effect", func(t *testing.T) {
		d := std.DefaultToolDefaults
		mapping := map[types.Effect]time.Duration{
			types.ReadOnly:   d.ReadOnlyTimeout,
			types.Idempotent: d.IdempotentTimeout,
			types.SideEffect: d.SideEffectTimeout,
			types.Effect(42): d.ReadOnlyTimeout,
		}
		for effect, want := range mapping {
			if got := d.Timeout(effect); got != want {
				t.Fatalf("Timeout(%v) = %v, want %v", effect, got, want)
			}
		}
	})

	t.Run("presets-carry-baseline", func(t *testing.T) {
		for name, build := range map[string]func() std.Preset{
			"interactive": std.Interactive,
			"agentic":     std.Agentic,
			"batch":       std.Batch,
		} {
			if got := build().ToolDefaults; got != std.DefaultToolDefaults {
				t.Errorf("%s carries %+v, want DefaultToolDefaults", name, got)
			}
			if got := build().WithoutLimits().ToolDefaults; got != std.DefaultToolDefaults {
				t.Errorf("%s WithoutLimits carries %+v, want DefaultToolDefaults", name, got)
			}
		}
	})

	t.Run("output-store-cap-agrees", func(t *testing.T) {
		if outputs.DefaultMaxOutput != std.DefaultToolDefaults.MaxOutput {
			t.Fatalf("outputs.DefaultMaxOutput = %d, want %d",
				outputs.DefaultMaxOutput, std.DefaultToolDefaults.MaxOutput)
		}
	})

	t.Run("policy-mirrors-spec-without-mutating-it", func(t *testing.T) {
		for _, effect := range []types.Effect{types.ReadOnly, types.Idempotent, types.SideEffect} {
			tool, err := gohan.NewTool("defaults_probe", "fresh spec mirrors the policy",
				func(context.Context, struct{}) (string, error) { return "", nil },
				gohan.WithEffect(effect))
			if err != nil {
				t.Fatal(err)
			}
			spec := tool.Spec()
			if spec.Timeout != std.DefaultToolDefaults.Timeout(effect) {
				t.Errorf("%v: spec timeout %v != policy %v",
					effect, spec.Timeout, std.DefaultToolDefaults.Timeout(effect))
			}
			if spec.MaxOutput != std.DefaultToolDefaults.MaxOutput {
				t.Errorf("%v: spec MaxOutput %d != policy %d",
					effect, spec.MaxOutput, std.DefaultToolDefaults.MaxOutput)
			}
		}
		tool, err := gohan.NewTool("override_probe", "explicit timeout wins",
			func(context.Context, struct{}) (string, error) { return "", nil },
			gohan.WithEffect(types.SideEffect),
			gohan.WithTimeout(1500*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		spec := tool.Spec()
		if spec.Timeout != 1500*time.Millisecond {
			t.Fatalf("override timeout = %v, want 1500ms kept against the SideEffect policy %v",
				spec.Timeout, std.DefaultToolDefaults.SideEffectTimeout)
		}
	})
}
