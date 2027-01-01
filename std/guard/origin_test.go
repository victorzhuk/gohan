package guard

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/types"
)

func TestContextProvenanceOrigin(t *testing.T) {
	og := NewOriginGuard()

	t.Run("guards.origin-not-caller-settable", func(t *testing.T) {
		for _, kind := range []types.OriginKind{types.OriginModel, types.OriginTool, types.OriginProvider, types.OriginOperator} {
			d, err := og.Decide(context.Background(), guards.GuardInput{
				Stage: types.StageInput,
				Blocks: []types.Block{
					types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: kind}}, Text: "hello"},
				},
			})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if d.Value.Action != guards.Block {
				t.Errorf("origin kind %d: Action = %v, want Block", kind, d.Value.Action)
			}
		}

		d, err := og.Decide(context.Background(), guards.GuardInput{
			Stage:  types.StageInput,
			Blocks: []types.Block{types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"}},
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if d.Value.Action != guards.Pass {
			t.Errorf("user origin: Action = %v, want Pass", d.Value.Action)
		}
	})
}

func TestOriginGuardNestedBlocks(t *testing.T) {
	og := NewOriginGuard()
	blocked := map[string]types.Block{
		"document": types.Document{Content: []types.Block{
			types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool}}, Text: "hello"},
		}},
		"tool result": types.ToolResult{Content: []types.Block{
			types.Reasoning{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginModel}}, Text: "hello"},
		}},
		"reasoning": types.Reasoning{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginProvider}}, Text: "hello"},
	}
	for name, block := range blocked {
		t.Run(name, func(t *testing.T) {
			d, err := og.Decide(context.Background(), guards.GuardInput{Stage: types.StageInput, Blocks: []types.Block{block}})
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if d.Value.Action != guards.Block {
				t.Fatalf("Action = %v, want Block", d.Value.Action)
			}
		})
	}

	d, err := og.Decide(context.Background(), guards.GuardInput{
		Stage: types.StageInput,
		Blocks: []types.Block{types.Document{
			BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}},
			Content: []types.Block{
				types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d.Value.Action != guards.Pass {
		t.Errorf("nested user origin: Action = %v, want Pass", d.Value.Action)
	}
}
