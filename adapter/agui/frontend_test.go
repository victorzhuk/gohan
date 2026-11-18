package agui

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestFrontend(t *testing.T) {
	t.Parallel()

	newTool := func(t *testing.T, wire Tool, opts ...FrontendToolOption) *FrontendTool {
		t.Helper()
		ft, err := NewFrontendTool(wire, opts...)
		if err != nil {
			t.Fatalf("NewFrontendTool: %v", err)
		}
		return ft
	}

	t.Run("default", func(t *testing.T) {
		t.Parallel()

		params := json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}`)
		spec := newTool(t, Tool{Name: "get_weather", Description: "Get weather", Parameters: params}).Spec()
		if spec.Name != "get_weather" || spec.Description != "Get weather" || string(spec.Schema) != string(params) {
			t.Fatalf("spec = %+v, want get_weather/Get weather with declared schema", spec)
		}
		if spec.Effect != types.ReadOnly || spec.Trust != types.Untrusted || spec.Deferred || !spec.Capabilities.Exfil {
			t.Fatalf("spec = %+v, want ReadOnly Untrusted Deferred=false Exfil=true", spec)
		}
	})

	t.Run("effect option", func(t *testing.T) {
		t.Parallel()

		spec := newTool(t, Tool{Name: "set_theme"}, WithFrontendEffect(types.SideEffect)).Spec()
		if spec.Effect != types.SideEffect {
			t.Fatalf("effect = %v, want SideEffect", spec.Effect)
		}
	})

	t.Run("exfil option", func(t *testing.T) {
		t.Parallel()

		spec := newTool(t, Tool{Name: "set_theme"}, WithFrontendExfil(false)).Spec()
		if spec.Capabilities.Exfil {
			t.Fatalf("exfil = true, want false")
		}
	})

	t.Run("empty parameters", func(t *testing.T) {
		t.Parallel()

		spec := newTool(t, Tool{Name: "noop"}).Spec()
		if string(spec.Schema) != `{"type":"object","additionalProperties":false}` {
			t.Fatalf("schema = %s, want default object schema", spec.Schema)
		}
	})

	t.Run("invalid name", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"", "Get-Weather", "9lives", strings.Repeat("a", 65)} {
			_, err := NewFrontendTool(Tool{Name: name})
			if !errors.Is(err, types.ErrToolName) {
				t.Fatalf("NewFrontendTool(%q) error = %v, want ErrToolName", name, err)
			}
		}
	})

	t.Run("call suspends", func(t *testing.T) {
		t.Parallel()

		tool := newTool(t, Tool{Name: "get_weather"})
		args := json.RawMessage(`{"city":"berlin"}`)
		suspend := func(t *testing.T, ctx context.Context) *types.SuspendError {
			t.Helper()
			res, err := tool.Call(ctx, args)
			if !reflect.DeepEqual(res, types.ToolResult{}) {
				t.Fatalf("result = %+v, want zero ToolResult", res)
			}
			var se *types.SuspendError
			if !errors.As(err, &se) {
				t.Fatalf("error = %v, want *types.SuspendError", err)
			}
			if se.Reason != types.AwaitingTool || se.Payload == nil {
				t.Fatalf("suspend = %+v, want AwaitingTool with payload", se)
			}
			return se
		}

		se := suspend(t, types.WithToolUse(t.Context(), types.ToolUse{ID: "tc1", Name: "get_weather"}))
		if id, ok := se.Payload.(string); !ok || id != "tc1" {
			t.Fatalf("payload = %#v, want tool call id tc1", se.Payload)
		}

		for _, tc := range []struct {
			name string
			ctx  context.Context
		}{
			{name: "no call context", ctx: t.Context()},
			{name: "empty call id", ctx: types.WithToolUse(t.Context(), types.ToolUse{ID: "", Name: "get_weather"})},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				payload, ok := suspend(t, tc.ctx).Payload.(json.RawMessage)
				if !ok {
					t.Fatalf("payload = %T, want json.RawMessage", payload)
				}
				var got, want any
				if err := json.Unmarshal(payload, &got); err != nil {
					t.Fatalf("unmarshal payload: %v", err)
				}
				if err := json.Unmarshal(args, &want); err != nil {
					t.Fatalf("unmarshal args: %v", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("payload = %v, want %v", got, want)
				}
			})
		}
	})

	t.Run("malformed parameters", func(t *testing.T) {
		t.Parallel()

		_, err := NewFrontendTool(Tool{Name: "broken", Parameters: json.RawMessage(`{"type":`)})
		if err == nil {
			t.Fatal("NewFrontendTool error = nil, want malformed parameters error")
		}
		if !strings.Contains(err.Error(), "parameters") {
			t.Fatalf("error = %v, want parameters error", err)
		}
	})
}
