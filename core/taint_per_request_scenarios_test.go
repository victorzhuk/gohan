package gohan_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func TestTaintPerRequestScenarios(t *testing.T) {
	model := func() *gohantest.ScriptedModel {
		return gohantest.NewScriptedModel(types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}})
	}
	base := func(t *testing.T) []types.Tool {
		t.Helper()
		private, err := gohan.NewTool("private_read", "", func(context.Context, struct{}) (struct{}, error) {
			return struct{}{}, nil
		}, gohan.WithPrivateRead(), gohan.WithEffect(types.ReadOnly))
		if err != nil {
			t.Fatal(err)
		}
		return []types.Tool{private}
	}
	request := func(t *testing.T, exfil bool) []types.Tool {
		t.Helper()
		tool := gohantest.NewFakeTool("send_email", gohantest.WithToolSpec(func(spec *types.ToolSpec) {
			spec.Trust = types.Untrusted
			spec.Capabilities.Exfil = exfil
		}))
		return []types.Tool{tool}
	}
	flow := func(ts []types.Tool, hook types.TaintHook) gohan.Option {
		return gohan.WithNativeAgent(gohan.NativeSpec{
			Request:     gohan.FlowRequest{Name: "refunds"},
			Profile:     "native",
			Tools:       ts,
			TaintPolicy: hook,
		})
	}
	conv := func(stack *gohan.Stack, tools []types.Tool) (gohan.Conversation, error) {
		return gohan.NewNativeConversationWithTools(stack, "refunds", tools,
			gohan.WithConversationRuns(stores.NewMemoryRuns()),
			gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
		)
	}

	t.Run("taint.per-request-tools-trifecta-checked", func(t *testing.T) {
		m := model()
		stack, err := testBuild(gohan.WithModels(m), flow(base(t), nil))
		if err != nil {
			t.Fatalf("Build with private-read tool: %v", err)
		}
		c, err := conv(stack, request(t, true))
		if c != nil {
			t.Fatalf("conversation = %v, want nil", c)
		}
		var trifecta types.ErrTaintTrifecta
		if !errors.As(err, &trifecta) || trifecta.Flow != "refunds" || !trifecta.Exfil || !trifecta.PrivateRead || !trifecta.Untrusted {
			t.Fatalf("conversation error = %v, want ErrTaintTrifecta for refunds with all legs true", err)
		}
	})

	t.Run("taint.per-request-tools-policy-admitted", func(t *testing.T) {
		m := model()
		hook := types.TaintHook(func(context.Context, types.ToolSpec, jsontext.Value) (types.TaintAction, []types.ArgTaint) {
			return types.TaintAllow, nil
		})
		stack, err := testBuild(gohan.WithModels(m), flow(base(t), hook))
		if err != nil {
			t.Fatalf("Build with policy: %v", err)
		}
		c, err := conv(stack, request(t, true))
		if err != nil {
			t.Fatalf("conversation with policy: %v", err)
		}
		if c == nil {
			t.Fatal("conversation = nil, want non-nil")
		}
	})

	t.Run("taint.per-request-tools-exfil-disabled", func(t *testing.T) {
		m := model()
		stack, err := testBuild(gohan.WithModels(m), flow(base(t), nil))
		if err != nil {
			t.Fatalf("Build with private-read tool: %v", err)
		}
		c, err := conv(stack, request(t, false))
		if err != nil {
			t.Fatalf("conversation without exfil: %v", err)
		}
		if c == nil {
			t.Fatal("conversation = nil, want non-nil")
		}
	})
}
