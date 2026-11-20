package flow

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"reflect"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRequestHumanParity(t *testing.T) {
	canonical, err := NewRequestHumanTool()
	if err != nil {
		t.Fatalf("canonical constructor: %v", err)
	}
	legacy, err := gohan.NewRequestHumanTool() //nolint:staticcheck // the parity subject is the deprecated legacy copy itself
	if err != nil {
		t.Fatalf("legacy constructor: %v", err)
	}

	t.Run("spec parity", func(t *testing.T) {
		c, l := canonical.Spec(), legacy.Spec()
		if c.Name != gohan.RequestHumanName || l.Name != gohan.RequestHumanName {
			t.Fatalf("names = %q, %q, want both %q", c.Name, l.Name, gohan.RequestHumanName)
		}
		if c.Description != RequestHumanDescription {
			t.Fatalf("canonical description = %q, want the exported default", c.Description)
		}
		if c.Effect != types.ReadOnly || l.Effect != types.ReadOnly {
			t.Fatalf("effects = %v, %v, want ReadOnly", c.Effect, l.Effect)
		}
		if c.Trust != types.Trusted || l.Trust != types.Trusted {
			t.Fatalf("trust = %v, %v, want Trusted", c.Trust, l.Trust)
		}
		if !reflect.DeepEqual(c, l) {
			t.Fatalf("specs diverge:\ncanonical: %+v\nlegacy:    %+v", c, l)
		}
	})

	t.Run("input schema parity", func(t *testing.T) {
		var c, l map[string]any
		if err := json.Unmarshal(canonical.Spec().Schema, &c); err != nil {
			t.Fatalf("canonical schema not JSON: %v", err)
		}
		if err := json.Unmarshal(legacy.Spec().Schema, &l); err != nil {
			t.Fatalf("legacy schema not JSON: %v", err)
		}
		if !reflect.DeepEqual(c, l) {
			t.Fatalf("schemas diverge:\ncanonical: %s\nlegacy:    %s", canonical.Spec().Schema, legacy.Spec().Schema)
		}
		props, ok := c["properties"].(map[string]any)
		if !ok {
			t.Fatalf("schema has no properties object: %s", canonical.Spec().Schema)
		}
		for _, key := range []string{"reason", "skill", "fields"} {
			if _, ok := props[key]; !ok {
				t.Fatalf("schema property %q missing", key)
			}
		}
		required, ok := c["required"].([]any)
		if !ok {
			t.Fatalf("schema has no required list: %s", canonical.Spec().Schema)
		}
		if want := []any{"reason", "skill", "fields"}; !reflect.DeepEqual(required, want) {
			t.Fatalf("required = %v, want %v", required, want)
		}
	})

	t.Run("handoff error parity", func(t *testing.T) {
		args := jsontext.Value(`{"reason":"needs approval","skill":"refunds","fields":{"order":"o-1"}}`)
		set := func(tool types.Tool) gohan.ToolSet {
			return gohan.ToolSetFunc(func(string) (types.Tool, bool) { return tool, true })
		}
		cRes, cErr := gohan.CallTool(context.Background(), set(canonical), gohan.RequestHumanName, args)
		lRes, lErr := gohan.CallTool(context.Background(), set(legacy), gohan.RequestHumanName, args)
		if cRes.Outcome != 0 || len(cRes.Content) != 0 || lRes.Outcome != 0 || len(lRes.Content) != 0 {
			t.Fatalf("results = %+v, %+v, want the zero ToolResult", cRes, lRes)
		}
		he, ok := errors.AsType[*types.HandoffError](cErr)
		if !ok {
			t.Fatalf("canonical call error = %v, want *types.HandoffError", cErr)
		}
		want := types.HandoffContext{Reason: "needs approval", Skill: "refunds", Fields: map[string]string{"order": "o-1"}}
		if !reflect.DeepEqual(he.Context, want) {
			t.Fatalf("canonical context = %+v, want %+v", he.Context, want)
		}
		lhe, ok := errors.AsType[*types.HandoffError](lErr)
		if !ok {
			t.Fatalf("legacy call error = %v, want *types.HandoffError", lErr)
		}
		if !reflect.DeepEqual(he.Context, lhe.Context) {
			t.Fatalf("contexts diverge: %+v vs %+v", he.Context, lhe.Context)
		}
		if he.Error() != lhe.Error() {
			t.Fatalf("error strings diverge: %q vs %q", he.Error(), lhe.Error())
		}
	})

	t.Run("reserved name collision", func(t *testing.T) {
		err := gohan.CheckToolCollisions([]gohan.RegisteredTool{
			{Spec: types.ToolSpec{Name: gohan.RequestHumanName}, Source: "user"},
		})
		if err == nil {
			t.Fatal("user registration under request_human returned no collision error")
		}
	})
}
