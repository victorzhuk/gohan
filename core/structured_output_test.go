package gohan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// fiveDeepSchema nests five object levels, one past the depth-4 strict
// bound (structured-output.unrepresentable-schema).
const fiveDeepSchema = `{
  "type": "object",
  "properties": {
    "a": {
      "type": "object",
      "properties": {
        "b": {
          "type": "object",
          "properties": {
            "c": {
              "type": "object",
              "properties": {
                "d": {
                  "type": "object",
                  "properties": {"e": {"type": "string"}},
                  "required": ["e"],
                  "additionalProperties": false
                }
              },
              "required": ["d"],
              "additionalProperties": false
            }
          },
          "required": ["c"],
          "additionalProperties": false
        }
      },
      "required": ["b"],
      "additionalProperties": false
    }
  },
  "required": ["a"],
  "additionalProperties": false
}`

func TestStructuredOutputHardening(t *testing.T) {
	t.Run("structured-output.cap-negotiation", func(t *testing.T) {
		s, err := testBuild(
			WithModels(
				gohantest.NewScriptedModel(profile("capped", true), gohantest.Text("ok")),
				gohantest.NewScriptedModel(profile("plain", false), gohantest.Text("ok")),
			),
			WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "a-plain-flow", Structured: true}, Profile: "plain"}),
			WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "z-capped-flow", Structured: true}, Profile: "capped"}),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		profiles := map[string]types.ModelProfile{
			"capped": profile("capped", true),
			"plain":  profile("plain", false),
		}
		plan, err := s.ResolveStrategies(FlowRequest{Name: "f", Structured: true}, profiles, "capped")
		if err != nil {
			t.Fatalf("ResolveStrategies on capped profile: %v", err)
		}
		if plan.Structured != StructuredConstrained {
			t.Errorf("capped profile resolved %v, want constrained", plan.Structured)
		}
		plan, err = s.ResolveStrategies(FlowRequest{Name: "f", Structured: true}, profiles, "plain")
		if err != nil {
			t.Fatalf("ResolveStrategies on uncapped profile: %v", err)
		}
		if plan.Structured != StructuredToolSchema {
			t.Errorf("uncapped profile resolved %v, want tool schema", plan.Structured)
		}
		if _, err := s.ResolveStrategies(FlowRequest{Name: "f", Strategy: StructuredConstrained}, profiles, "plain"); !errors.Is(err, ErrStrategyUnsupported) {
			t.Fatalf("err = %v, want ErrStrategyUnsupported for explicit constrained on the uncapped profile", err)
		}
		var gotPlain, gotCapped bool
		for _, e := range nativeMatrixEntries(s.native) {
			switch e.Flow {
			case "a-plain-flow":
				gotPlain = true
				if e.Structured != "tool_schema" || e.Profile != "plain" {
					t.Errorf("matrix entry %+v, want plain/tool_schema", e)
				}
			case "z-capped-flow":
				gotCapped = true
				if e.Structured != "constrained" || e.Profile != "capped" {
					t.Errorf("matrix entry %+v, want capped/constrained", e)
				}
			}
		}
		if !gotPlain || !gotCapped {
			t.Fatalf("resolved matrix missing entries: plain=%t capped=%t", gotPlain, gotCapped)
		}
	})

	t.Run("structured-output.unrepresentable-schema", func(t *testing.T) {
		_, err := testBuild(
			WithModels(gohantest.NewScriptedModel(profile("capped", true), gohantest.Text("ok"))),
			WithNativeAgent(NativeSpec{
				Request:      FlowRequest{Name: "extract", Structured: true},
				Profile:      "capped",
				ModelOptions: types.ModelOptions{ResponseSchema: json.RawMessage(fiveDeepSchema)},
			}),
		)
		if err == nil {
			t.Fatal("Build accepted a schema nested 5 deep under Constrained")
		}
		for _, part := range []string{"extract", "properties.a.properties.b.properties.c.properties.d", "maximum depth 4"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
	})

	t.Run("structured-output.reason-first", func(t *testing.T) {
		schema := json.RawMessage(`{
  "type": "object",
  "properties": {"answer": {"type": "string"}},
  "required": ["answer"],
  "additionalProperties": false
}`)
		search := &fakeNativeTool{spec: types.ToolSpec{Name: "search", Effect: types.ReadOnly}}
		// The pinned schema rides in ResponseSchema on every assembled
		// request; no unconstrained reasoning phase may move it into Extra.
		carriesSchema := func(req types.ModelRequest) error {
			if !bytes.Equal(req.Options.ResponseSchema, schema) {
				return fmt.Errorf("request carries %s, want the pinned response schema", req.Options.ResponseSchema)
			}
			if _, ok := req.Options.Extra["reason_first"]; ok {
				return errors.New("request Extra carries reason_first")
			}
			return nil
		}
		model := gohantest.NewScriptedModel(profile("capped", true),
			gohantest.ToolCall("search", map[string]any{"q": "invoice total"}).WithAssert(carriesSchema),
			gohantest.Text("done").WithAssert(carriesSchema),
		)
		spec := nativeSpec("extract", "capped")
		spec.ModelOptions = types.ModelOptions{ResponseSchema: schema}
		spec.Tools = []types.Tool{search}
		spec.Assemble = func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{
				System:   in.System,
				Tools:    in.Tools,
				Messages: append(slices.Clone(in.History), in.Input...),
			}, nil
		}
		s, err := testBuild(
			WithModels(model),
			WithNativeAgent(spec),
			WithStores(stores.Stores{SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		conv, err := NewNativeConversation(s, "extract",
			WithConversationRuns(stores.NewMemoryRuns(
				stores.WithMemoryRunClock(time.Now),
				stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
					p, ok := types.PrincipalFrom(ctx)
					return types.RunInfo{Principal: p}, ok
				}),
			)),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		)
		if err != nil {
			t.Fatalf("new native conversation: %v", err)
		}
		res := collectStream(conv.Send(principalCtx(context.Background()), "sess-reason-first", userMsg("hi")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		if _, ok := res.evs[len(res.evs)-1].(types.Done); !ok {
			t.Fatalf("send ended with %T, want Done", res.evs[len(res.evs)-1])
		}
		if got := len(model.Requests()); got != 2 {
			t.Fatalf("model calls = %d, want one per scripted turn", got)
		}
		if ex := s.Explain("extract"); ex.Strategies.Structured != "constrained" {
			t.Errorf("Explain strategy = %q, want constrained", ex.Strategies.Structured)
		}
	})
}
