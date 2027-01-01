package cache

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func TestKeyRepair(t *testing.T) {
	ctx := principal("t1", "u1")

	t.Run("duration in tool spec is hashable", func(t *testing.T) {
		in := input()
		in.Request.Tools = []types.ToolSpec{{
			Name:    "lookup",
			Schema:  json.RawMessage(`{"type":"object"}`),
			Timeout: 1500 * time.Millisecond,
		}}
		if _, err := Key(ctx, in); err != nil {
			t.Fatalf("Key: %v", err)
		}
	})

	t.Run("tool spec with verify callback is hashable", func(t *testing.T) {
		spec := types.ToolSpec{
			Name:           "lookup",
			Description:    "fetch a record",
			Schema:         json.RawMessage(`{"type":"object"}`),
			Effect:         types.SideEffect,
			RequiredScopes: []string{"records:read"},
			Timeout:        1500 * time.Millisecond,
			ReadBack:       "read-back",
			MaxOutput:      1024,
			Egress: &types.EgressPolicy{
				Allow:   []string{"api.example"},
				Timeout: 2 * time.Second,
			},
			FingerprintFields: []string{"id"},
			Verify: func(context.Context, json.RawMessage, types.ToolResult) (types.Outcome, error) {
				return types.Succeeded, nil
			},
		}
		withCallback := input()
		withCallback.Request.Tools = []types.ToolSpec{spec}
		got := key(t, ctx, withCallback)

		noVerify := spec
		noVerify.Verify = nil
		withoutCallback := input()
		withoutCallback.Request.Tools = []types.ToolSpec{noVerify}
		if got != key(t, ctx, withoutCallback) {
			t.Fatal("Verify callback changed the cache key")
		}
	})

	t.Run("map order does not change the key", func(t *testing.T) {
		left := input()
		left.Request.Options.Extra = map[string]any{
			"beta":  2,
			"alpha": 1,
			"nested": map[string]any{
				"z": 26,
				"a": 1,
			},
		}
		right := input()
		right.Request.Options.Extra = make(map[string]any)
		right.Request.Options.Extra["nested"] = map[string]any{"a": 1, "z": 26}
		right.Request.Options.Extra["alpha"] = 1
		right.Request.Options.Extra["beta"] = 2
		if key(t, ctx, left) != key(t, ctx, right) {
			t.Fatal("equal maps in different insertion orders produced different keys")
		}
		other := input()
		other.Request.Options.Extra = map[string]any{"alpha": 9, "beta": 2}
		if key(t, ctx, left) == key(t, ctx, other) {
			t.Fatal("different Extra values produced an equal key")
		}
	})

	t.Run("assembler mark is stripped without mutating the caller", func(t *testing.T) {
		plain := input()
		plain.Request.Options.Extra = map[string]any{"keep": "value"}
		marked := input()
		marked.Request.Options.Extra = map[string]any{
			"keep":          "value",
			chains.ExtraKey: chains.Outcome{Hit: true, Tokens: 7},
		}
		if key(t, ctx, plain) != key(t, ctx, marked) {
			t.Fatal("assembler outcome mark changed the key")
		}
		if _, ok := marked.Request.Options.Extra[chains.ExtraKey]; !ok {
			t.Fatal("Key mutated the caller's Extra map")
		}
	})

	t.Run("invalid scopes are refused", func(t *testing.T) {
		for _, scope := range []Scope{"", Scope("tenant"), Scope("region")} {
			in := input()
			in.Scope = scope
			if _, err := Key(ctx, in); !errors.Is(err, ErrInvalidScope) {
				t.Fatalf("scope %q: error = %v, want ErrInvalidScope", scope, err)
			}
		}
	})
}
