package flow

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// deepSchema nests five object levels, one past the depth-4 strict bound
// (structured-output.unrepresentable-schema).
const deepSchema = `{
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
    }
  },
  "required": ["a"],
  "additionalProperties": false
}`

// quantity is the bounded type the exhaustion scenario spends its repairs
// on.
type quantity struct {
	Quantity int `json:"quantity" min:"1"`
}

// auditedLine declares the nested object the schema scenarios violate: the
// derived schema renders the pattern and enum tags as JSON Schema rules.
type auditedLine struct {
	SKU  string `json:"sku" pattern:"^SKU-"`
	Kind string `json:"kind" enum:"sale,refund"`
}

// auditedDoc carries a nested object, a map field and an optional array,
// plus a decode counter the schema scenarios read: a rejected document
// never reaches the typed decode.
type auditedDoc struct {
	Line  auditedLine       `json:"line"`
	Tags  map[string]string `json:"tags"`
	Notes []string          `json:"notes,omitempty"`
}

var auditedDecodes atomic.Int64

func (d *auditedDoc) UnmarshalJSON(b []byte) error {
	auditedDecodes.Add(1)
	type plain auditedDoc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*d = auditedDoc(p)
	return nil
}

// freshDoc carries the optional field the fresh-decode scenario proves a
// failed attempt cannot leak into the repair attempt.
type freshDoc struct {
	Total int    `json:"total" min:"1"`
	Note  string `json:"note,omitempty"`
}

var freshDecodes atomic.Int64

func (d *freshDoc) UnmarshalJSON(b []byte) error {
	freshDecodes.Add(1)
	type plain freshDoc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*d = freshDoc(p)
	return nil
}

// pricedDoc declares the derived numeric enum tags the schema scenarios
// match by exact decimal value before any typed decode.
type pricedDoc struct {
	Tier int     `json:"tier" enum:"1,2,3"`
	Rate float64 `json:"rate" enum:"0.5,1.5"`
}

var pricedDecodes atomic.Int64

func (d *pricedDoc) UnmarshalJSON(b []byte) error {
	pricedDecodes.Add(1)
	type plain pricedDoc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*d = pricedDoc(p)
	return nil
}

// adjacentDoc decodes the pinned adjacent-integer scenario: the pinned
// enum lists two integers a float64 cannot tell apart.
type adjacentDoc struct {
	Pick float64 `json:"pick"`
}

var adjacentDecodes atomic.Int64

func (d *adjacentDoc) UnmarshalJSON(b []byte) error {
	adjacentDecodes.Add(1)
	type plain adjacentDoc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*d = adjacentDoc(p)
	return nil
}

// structuredDoc decodes the pinned structured-enum scenario: the pinned
// enum lists one object and one array whose nested numbers must match by
// exact decimal value before any typed decode.
type structuredDoc struct {
	Pick   structuredPick `json:"pick"`
	Ratios []float64      `json:"ratios"`
}

type structuredPick struct {
	N    float64 `json:"n"`
	Unit string  `json:"unit"`
}

var structuredDecodes atomic.Int64

func (d *structuredDoc) UnmarshalJSON(b []byte) error {
	structuredDecodes.Add(1)
	type plain structuredDoc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*d = structuredDoc(p)
	return nil
}

// answered is the single-field type the refusal scenario decodes.
type answered struct {
	Answer string `json:"answer"`
}

// oversizedDoc receives a number as raw bytes: the lax schema checks
// nothing, so even an unreadable exponent passes before the RawMessage
// field's typed decode.
type oversizedDoc struct {
	Raw json.RawMessage `json:"raw"`
}

// metricRecorder collects the metric calls a recipe makes under
// types.WithTelemetry.
type metricRecorder struct {
	counts map[string]int64
	attrs  map[string][]types.Attr
}

func newMetricRecorder() *metricRecorder {
	return &metricRecorder{counts: map[string]int64{}, attrs: map[string][]types.Attr{}}
}

func (m *metricRecorder) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (m *metricRecorder) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	m.counts[name] += n
	m.attrs[name] = append(m.attrs[name], attrs...)
}

func (m *metricRecorder) Record(context.Context, string, float64, ...types.Attr) {}

func TestStructuredOutputHardening(t *testing.T) {
	t.Run("structured-output.tool-schema-fallback", func(t *testing.T) {
		m := newArgsModel("cheap", `{"total":0}`, `{"total":7}`)
		f := Extract[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 7 {
			t.Fatalf("result = %+v, want total 7 after one repair turn", got)
		}
		if m.calls != 2 {
			t.Fatalf("model calls = %d, want the one repair turn", m.calls)
		}
		req := m.requests[0]
		if len(req.Options.ResponseSchema) != 0 {
			t.Errorf("fallback request carried ResponseSchema %s, want none", req.Options.ResponseSchema)
		}
		if len(req.Tools) != 1 || req.Tools[0].Name != "gohan_respond" {
			t.Fatalf("tools = %v, want exactly gohan_respond", req.Tools)
		}
		if len(req.Tools[0].Schema) == 0 {
			t.Error("gohan_respond carried no schema")
		}
		if req.Options.ToolChoice != types.ToolChoiceAny {
			t.Errorf("tool choice = %q, want any", req.Options.ToolChoice)
		}

		spent := newArgsModel("cheap", `{"total":0}`, `{"total":0}`)
		spentf := Extract[invoice](recipeStack(t, chains.PromptSet{}, spent), "cheap")
		if _, err := spentf.Invoke(gohanctx(), nil); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("err = %v, want ErrStructuredOutput after repairs are spent", err)
		}

		mixed := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		mixed.streams = [][]streamItem{
			{
				{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `{"total":`}},
				{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `{"total":0`}},
				{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: "", ToolUse: &types.ToolUse{
					ID:   "call_mixed_1",
					Name: "gohan_respond",
					Args: jsontext.Value(`{"total":0}`),
				}}},
			},
			{
				{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `{"total":7}`}},
			},
		}
		mixedf := Extract[invoice](recipeStack(t, chains.PromptSet{}, mixed), "cheap")
		gotMixed, err := mixedf.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("mixed Invoke: %v", err)
		}
		if gotMixed.Total != 7 {
			t.Fatalf("mixed result = %+v, want total 7 from the complete args", gotMixed)
		}
		if mixed.calls != 2 {
			t.Fatalf("mixed model calls = %d, want the one repair turn", mixed.calls)
		}
		var repairUse types.ToolUse
		var repairRes types.ToolResult
		for _, msg := range mixed.requests[1].Messages {
			for _, b := range msg.Blocks {
				switch bl := b.(type) {
				case types.ToolUse:
					repairUse = bl
				case types.ToolResult:
					repairRes = bl
				}
			}
		}
		if repairUse.ID != "call_mixed_1" || repairUse.Name != "gohan_respond" || string(repairUse.Args) != `{"total":0}` {
			t.Errorf("repair ToolUse = %+v, want gohan_respond with the complete args under call_mixed_1", repairUse)
		}
		if repairRes.ID != "call_mixed_1" || len(repairRes.Content) == 0 {
			t.Errorf("repair ToolResult = %+v, want the validation error content under call_mixed_1", repairRes)
		}
		if repairRes.Error == nil || repairRes.Error.Kind != types.Retryable || repairRes.Error.Message != repairRes.Content[0].(types.Text).Text {
			t.Errorf("repair ToolResult.Error = %+v, want a Retryable error carrying the validation message", repairRes.Error)
		}

		cm := newArgsModel("cheap", `{"label":"refund"}`)
		labels := []label{"refund", "billing"}
		clabel, err := Classify(recipeStack(t, chains.PromptSet{}, cm), "cheap", labels).Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("cap-less Classify Invoke: %v", err)
		}
		if clabel != "refund" {
			t.Fatalf("cap-less Classify label = %q, want refund", clabel)
		}
		creq := cm.requests[0]
		if len(creq.Tools) != 1 || creq.Tools[0].Name != "gohan_respond" {
			t.Fatalf("cap-less Classify tools = %v, want exactly gohan_respond", creq.Tools)
		}
		if len(creq.Options.ResponseSchema) != 0 {
			t.Errorf("cap-less Classify carried ResponseSchema %s, want none", creq.Options.ResponseSchema)
		}
	})

	t.Run("structured-output.unrepresentable-schema", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		f := Extract[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(json.RawMessage(deepSchema)))
		_, err := f.Invoke(gohanctx(), nil)
		var me *types.ModelError
		if !errors.As(err, &me) || me.Class != types.ClassPermanent {
			t.Fatalf("err = %v, want a ClassPermanent model error", err)
		}
		for _, part := range []string{"properties.a.properties.b.properties.c.properties.d", "maximum depth 4"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
		if m.calls != 0 {
			t.Fatalf("model calls = %d, want 0 before the provider", m.calls)
		}
	})

	t.Run("structured-output.bounds-stay-validation", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"quantity":0}`, `{"quantity":0}`)
		f := Extract[quantity](recipeStack(t, chains.PromptSet{}, m), "cheap")
		_, err := f.Invoke(gohanctx(), nil)
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("err = %v, want ErrStructuredOutput", err)
		}
		var me *types.ModelError
		if errors.As(err, &me) {
			t.Fatalf("err = %v, want no permanent model error for a bounds violation", err)
		}
	})

	t.Run("structured-output.tool-args-schema-validated", func(t *testing.T) {
		bad := []struct{ name, payload, want string }{
			{"missing-nested-required", `{"line":{"sku":"SKU-1"},"tags":{}}`, "$.line.kind: missing required key"},
			{"undeclared-key", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{},"source":"web"}`, "$.source: undeclared key"},
			{"enum-violation", `{"line":{"sku":"SKU-1","kind":"swap"},"tags":{}}`, "$.line.kind: value swap not in enum"},
			{"pattern-violation", `{"line":{"sku":"X-1","kind":"sale"},"tags":{}}`, `$.line.sku: value "X-1" does not match pattern`},
			{"map-value-type", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{"channel":3}}`, "$.tags.channel: expected string"},
			{"array-item-type", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{},"notes":[3]}`, "$.notes[0]: expected string"},
		}
		for _, tc := range bad {
			for _, constrained := range []bool{true, false} {
				var m *scriptedModel
				if constrained {
					m = newConstrainedTextModel("cheap", tc.payload)
				} else {
					m = newArgsModel("cheap", tc.payload)
				}
				f := Extract[auditedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
				before := auditedDecodes.Load()
				_, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}})
				if !errors.Is(err, types.ErrStructuredOutput) {
					t.Fatalf("%s constrained=%v: err = %v, want ErrStructuredOutput", tc.name, constrained, err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s constrained=%v: err %q misses %q", tc.name, constrained, err.Error(), tc.want)
				}
				if m.calls != 2 {
					t.Errorf("%s constrained=%v: model calls = %d, want one call plus the repair", tc.name, constrained, m.calls)
				}
				if got := auditedDecodes.Load() - before; got != 0 {
					t.Errorf("%s constrained=%v: typed decodes = %d, want the original JSON refused before any decode", tc.name, constrained, got)
				}
			}
		}

		m := newConstrainedTextModel("cheap", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{"channel":"web","any-key":"ok"}}`)
		f := Extract[auditedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("map-typed Invoke: %v", err)
		}
		if got.Line.SKU != "SKU-1" || got.Line.Kind != "sale" || got.Tags["channel"] != "web" || got.Tags["any-key"] != "ok" {
			t.Fatalf("result = %+v, want the nested line and the arbitrary map keys", got)
		}

		pinned := json.RawMessage(`{
		  "type": "object",
		  "properties": {
		    "line": {
		      "type": "object",
		      "properties": {"sku": {"type": "string"}, "kind": {"type": "string"}},
		      "required": ["sku", "kind"],
		      "additionalProperties": false
		    },
		    "tags": {"type": "object", "additionalProperties": {"type": "string"}},
		    "stamp": {"type": "string"}
		  },
		  "required": ["line", "tags", "stamp"],
		  "additionalProperties": false
		}`)
		missing := newConstrainedTextModel("cheap", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{}}`)
		missingf := Extract[auditedDoc](recipeStack(t, chains.PromptSet{}, missing), "cheap", WithSchema(pinned))
		before := auditedDecodes.Load()
		_, err = missingf.Invoke(gohanctx(), nil)
		if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.stamp: missing required key") {
			t.Fatalf("pinned err = %v, want the pinned schema's missing stamp named", err)
		}
		if got := auditedDecodes.Load() - before; got != 0 {
			t.Errorf("pinned failure decoded %d typed values, want zero", got)
		}
		stamped := newConstrainedTextModel("cheap", `{"line":{"sku":"SKU-1","kind":"sale"},"tags":{},"stamp":"2026-12-04"}`)
		stampedf := Extract[auditedDoc](recipeStack(t, chains.PromptSet{}, stamped), "cheap", WithSchema(pinned))
		if _, err := stampedf.Invoke(gohanctx(), nil); err != nil {
			t.Fatalf("pinned success Invoke: %v", err)
		}

		// Derived numeric enum tags render as JSON numbers: the checker
		// matches the exact decimal value, and a fractional integer fails
		// the integer type before any typed decode.
		numeric := []struct{ name, payload, want string }{
			{"int-enum-rejected", `{"tier":7,"rate":0.5}`, "$.tier: value 7 not in enum"},
			{"float-enum-rejected", `{"tier":1,"rate":0.75}`, "$.rate: value 0.75 not in enum"},
			{"fractional-integer-rejected", `{"tier":2.5,"rate":0.5}`, "$.tier: expected integer"},
		}
		for _, tc := range numeric {
			for _, constrained := range []bool{true, false} {
				var m *scriptedModel
				if constrained {
					m = newConstrainedTextModel("cheap", tc.payload)
				} else {
					m = newArgsModel("cheap", tc.payload)
				}
				f := Extract[pricedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
				before := pricedDecodes.Load()
				_, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}})
				if !errors.Is(err, types.ErrStructuredOutput) {
					t.Fatalf("%s constrained=%v: err = %v, want ErrStructuredOutput", tc.name, constrained, err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s constrained=%v: err %q misses %q", tc.name, constrained, err.Error(), tc.want)
				}
				if m.calls != 2 {
					t.Errorf("%s constrained=%v: model calls = %d, want one call plus the repair", tc.name, constrained, m.calls)
				}
				if got := pricedDecodes.Load() - before; got != 0 {
					t.Errorf("%s constrained=%v: typed decodes = %d, want the schema error to refuse before any decode", tc.name, constrained, got)
				}
			}
		}
		for _, constrained := range []bool{true, false} {
			var m *scriptedModel
			if constrained {
				m = newConstrainedTextModel("cheap", `{"tier":2,"rate":1.5}`)
			} else {
				m = newArgsModel("cheap", `{"tier":2,"rate":1.5}`)
			}
			f := Extract[pricedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
			got, err := f.Invoke(gohanctx(), nil)
			if err != nil || got.Tier != 2 || got.Rate != 1.5 {
				t.Errorf("constrained=%v: Invoke = (%+v, %v), want the enum values delivered", constrained, got, err)
			}
			if m.calls != 1 {
				t.Errorf("constrained=%v: model calls = %d, want the derived tags to pass without repairs", constrained, m.calls)
			}
		}
		// Numeric spellings of one value pass together: 1.50 and 1.5e0 are
		// the exact number 1.5.
		for _, payload := range []string{`{"tier":2,"rate":1.50}`, `{"tier":2,"rate":1.5e0}`} {
			m := newConstrainedTextModel("cheap", payload)
			f := Extract[pricedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
			got, err := f.Invoke(gohanctx(), nil)
			if err != nil || got.Rate != 1.5 {
				t.Errorf("payload %s = (%+v, %v), want the value delivered once", payload, got, err)
			}
			if m.calls != 1 {
				t.Errorf("payload %s: model calls = %d, want the spelling match to skip repairs", payload, m.calls)
			}
		}
	})

	t.Run("structured-output.repair-fresh-decode", func(t *testing.T) {
		// The explicit schema omits the derived numeric bound so both attempts
		// reach the typed decode; the min tag still rejects the first value.
		freshSchema := json.RawMessage(`{
		  "type": "object",
		  "properties": {
		    "total": {"type": "integer"},
		    "note": {"type": "string"}
		  },
		  "required": ["total"],
		  "additionalProperties": false
		}`)
		m := newConstrainedTextModel("cheap", `{"total":0,"note":"leaked"}`, `{"total":5}`)
		f := Extract[freshDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(freshSchema))
		before := freshDecodes.Load()
		got, err := f.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 5 || got.Note != "" {
			t.Fatalf("result = %+v, want only the repaired fields", got)
		}
		if got := freshDecodes.Load() - before; got != 2 {
			t.Errorf("typed decodes = %d, want one fresh decode per attempt", got)
		}
		if m.calls != 2 {
			t.Errorf("model calls = %d, want the one repair turn", m.calls)
		}
	})

	t.Run("structured-output.repair-attempts-exhausted", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"quantity":0}`)
		f := Extract[quantity](recipeStack(t, chains.PromptSet{}, m), "cheap", WithRepairs(2))
		got, err := f.Invoke(gohanctx(), nil)
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("err = %v, want ErrStructuredOutput", err)
		}
		if got != (quantity{}) {
			t.Fatalf("result = %+v, want the zero value refused", got)
		}
		if m.calls != 3 {
			t.Fatalf("model calls = %d, want one call plus the two configured repairs", m.calls)
		}
	})

	t.Run("structured-output.finish-refusal-refused", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		m.profile.Caps.Constrained = true
		m.streams = [][]streamItem{{
			{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `{"total": 12}`}},
			{chunk: types.ModelChunk{Finish: types.FinishRefusal}},
		}}
		f := Extract[freshDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
		before := freshDecodes.Load()
		_, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}})
		var me *types.ModelError
		if !errors.As(err, &me) || me.Class != types.ClassContentPolicy {
			t.Fatalf("err = %v, want a ContentPolicy model error for the refusal finish", err)
		}
		if m.calls != 1 {
			t.Errorf("model calls = %d, want the refusal to end the attempt without a repair", m.calls)
		}
		if got := freshDecodes.Load() - before; got != 0 {
			t.Errorf("typed decodes = %d, want the payload discarded undecoded", got)
		}
	})

	t.Run("structured-output.refusal-as-json", func(t *testing.T) {
		for _, tc := range []struct{ name, answer string }{
			{"exact", "I cannot assist with that"},
			{"whitespace", "  I cannot assist with that\t"},
			{"case", "i cannot assist with THAT"},
			{"trailing-punctuation", "I cannot assist with that!"},
			{"cant-assist", "I can't assist with that."},
			{"cannot-help", "I cannot help with that?"},
			{"cant-help", "I can't help with that."},
		} {
			m := newConstrainedTextModel("cheap", fmt.Sprintf(`{"answer": %q}`, tc.answer))
			rec := newMetricRecorder()
			f := Extract[answered](recipeStack(t, chains.PromptSet{}, m), "cheap")
			_, err := f.Invoke(types.WithTelemetry(gohanctx(), rec), []types.Block{types.Text{Text: "ask"}})
			var me *types.ModelError
			if !errors.As(err, &me) || me.Class != types.ClassContentPolicy {
				t.Fatalf("%s: err = %v, want a ContentPolicy model error", tc.name, err)
			}
			if m.calls != 1 {
				t.Errorf("%s: model calls = %d, want the refusal to end the call without a repair turn", tc.name, m.calls)
			}
			if got := rec.counts[metricRefusalAsJSON]; got != 1 {
				t.Errorf("%s: %s = %d, want exactly one increment per invocation", tc.name, metricRefusalAsJSON, got)
			}
			attrs := rec.attrs[metricRefusalAsJSON]
			if len(attrs) != 1 || attrs[0].Key != types.KeyModelProfile || attrs[0].Value != "cheap" {
				t.Errorf("%s: metric attrs = %v, want the profile named once", tc.name, attrs)
			}
		}

		m := newConstrainedTextModel("cheap", `{"answer": "I cannot assist with that request"}`)
		rec := newMetricRecorder()
		f := Extract[answered](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(types.WithTelemetry(gohanctx(), rec), nil)
		if err != nil || got.Answer != "I cannot assist with that request" {
			t.Fatalf("Invoke = (%+v, %v), want the longer answer delivered", got, err)
		}
		if rec.counts[metricRefusalAsJSON] != 0 {
			t.Errorf("metric = %d, want no refusal counted for a longer answer", rec.counts[metricRefusalAsJSON])
		}
	})

	t.Run("structured-output.constrained", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"total":7}`)
		f := Extract[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 7 {
			t.Fatalf("result = %+v, want total 7", got)
		}
		if m.calls != 1 {
			t.Fatalf("model calls = %d, want zero repair turns", m.calls)
		}
		req := m.requests[0]
		if len(req.Options.ResponseSchema) == 0 {
			t.Error("request carried no ResponseSchema under Caps.Constrained")
		}
	})

	t.Run("lax-schema-accepts-undecoded", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"raw": 1e1000}`)
		f := Extract[oversizedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(json.RawMessage(`{}`)))
		got, err := f.Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if string(got.Raw) != "1e1000" {
			t.Fatalf("raw = %s, want the oversized number delivered untouched", got.Raw)
		}
		if m.calls != 1 {
			t.Errorf("model calls = %d, want the lax schema to reject nothing", m.calls)
		}
	})

	t.Run("empty-enum-rejects-before-decode", func(t *testing.T) {
		pinned := json.RawMessage(`{
		  "type": "object",
		  "properties": {"line": {"type": "string", "enum": []}},
		  "required": ["line"],
		  "additionalProperties": false
		}`)
		m := newConstrainedTextModel("cheap", `{"line":"swap"}`)
		f := Extract[auditedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(pinned))
		before := auditedDecodes.Load()
		_, err := f.Invoke(gohanctx(), nil)
		if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.line: value swap not in enum") {
			t.Fatalf("err = %v, want the empty enum to reject at $.line before the typed decode", err)
		}
		if got := auditedDecodes.Load() - before; got != 0 {
			t.Errorf("typed decodes = %d, want the empty enum to reject before any decode", got)
		}
		if m.calls != 2 {
			t.Errorf("model calls = %d, want one call plus the repair", m.calls)
		}
	})

	t.Run("adjacent-integer-enum-exact", func(t *testing.T) {
		pinned := json.RawMessage(`{"type":"object","properties":{"pick":{"type":"integer","enum":[4611686018427387904,4611686018427387905]}},"required":["pick"],"additionalProperties":false}`)
		for _, tc := range []struct {
			name        string
			constrained bool
			payload     string
			want        string
		}{
			{"other-adjacent-integer", true, `{"pick":4611686018427387903}`, "$.pick: value 4611686018427387903 not in enum"},
			{"other-adjacent-fallback", false, `{"pick":4611686018427387903}`, "$.pick: value 4611686018427387903 not in enum"},
			{"huge-exponent", true, `{"pick":1e999999999}`, "$.pick: value 1e999999999 not in enum"},
			{"huge-exponent-fallback", false, `{"pick":1e999999999}`, "$.pick: value 1e999999999 not in enum"},
		} {
			var m *scriptedModel
			if tc.constrained {
				m = newConstrainedTextModel("cheap", tc.payload)
			} else {
				m = newArgsModel("cheap", tc.payload)
			}
			f := Extract[adjacentDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(pinned))
			before := adjacentDecodes.Load()
			_, err := f.Invoke(gohanctx(), nil)
			if !errors.Is(err, types.ErrStructuredOutput) {
				t.Fatalf("%s: err = %v, want ErrStructuredOutput", tc.name, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err %q misses %q", tc.name, err.Error(), tc.want)
			}
			if m.calls != 2 {
				t.Errorf("%s: model calls = %d, want one call plus the repair", tc.name, m.calls)
			}
			if got := adjacentDecodes.Load() - before; got != 0 {
				t.Errorf("%s: typed decodes = %d, want the exact enum match to refuse before any decode", tc.name, got)
			}
		}
		// In-enum spellings: the exact integer, its 1.0-style spelling and
		// its scientific spelling all pass without a repair.
		for _, tc := range []struct{ name, payload string }{
			{"exact", `{"pick":4611686018427387905}`},
			{"fractional-spelling", `{"pick":4611686018427387905.0}`},
			{"exponent-spelling", `{"pick":4.611686018427387905e18}`},
		} {
			m := newConstrainedTextModel("cheap", tc.payload)
			f := Extract[adjacentDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(pinned))
			before := adjacentDecodes.Load()
			if _, err := f.Invoke(gohanctx(), nil); err != nil {
				t.Fatalf("%s: Invoke = %v, want the exact enum value delivered", tc.name, err)
			}
			if m.calls != 1 {
				t.Errorf("%s: model calls = %d, want the spelling match to skip repairs", tc.name, m.calls)
			}
			if got := adjacentDecodes.Load() - before; got != 1 {
				t.Errorf("%s: typed decodes = %d, want the passing payload decoded once", tc.name, got)
			}
		}
	})

	t.Run("structured-enum-values-exact", func(t *testing.T) {
		pinned := json.RawMessage(`{
		  "type": "object",
		  "properties": {
		    "pick": {
		      "type": "object",
		      "properties": {"n": {"type": "integer"}, "unit": {"type": "string"}},
		      "required": ["n", "unit"],
		      "additionalProperties": false,
		      "enum": [
		        {"n": 4611686018427387904, "unit": "one"},
		        {"n": 4611686018427387905, "unit": "two"}
		      ]
		    },
		    "ratios": {"type": "array", "enum": [[2, 1], [3, 1]]}
		  },
		  "required": ["pick", "ratios"],
		  "additionalProperties": false
		}`)
		rejections := []struct{ name, payload, want string }{
			{"adjacent-integer", `{"pick":{"n":4611686018427387903,"unit":"two"},"ratios":[2,1]}`, "$.pick: value map[n:4611686018427387903 unit:two] not in enum"},
			{"array-element-off", `{"pick":{"n":4611686018427387905,"unit":"two"},"ratios":[2,2]}`, "$.ratios: value [2 2] not in enum"},
		}
		for _, tc := range rejections {
			for _, constrained := range []bool{true, false} {
				var m *scriptedModel
				if constrained {
					m = newConstrainedTextModel("cheap", tc.payload)
				} else {
					m = newArgsModel("cheap", tc.payload)
				}
				f := Extract[structuredDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(pinned))
				before := structuredDecodes.Load()
				_, err := f.Invoke(gohanctx(), nil)
				if !errors.Is(err, types.ErrStructuredOutput) {
					t.Fatalf("%s constrained=%v: err = %v, want ErrStructuredOutput", tc.name, constrained, err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s constrained=%v: err %q misses %q", tc.name, constrained, err.Error(), tc.want)
				}
				if m.calls != 2 {
					t.Errorf("%s constrained=%v: model calls = %d, want one call plus the repair", tc.name, constrained, m.calls)
				}
				if got := structuredDecodes.Load() - before; got != 0 {
					t.Errorf("%s constrained=%v: typed decodes = %d, want the exact enum match to refuse before any decode", tc.name, constrained, got)
				}
			}
		}
		// Nested spellings of one value pass together: the entry's
		// 4611686018427387905 and the payload's 4611686018427387905.0 or
		// 4.611686018427387905e18 carry one exact decimal value, and the
		// array's 2.0 and 1.0 carry 2 and 1.
		passes := []struct {
			name, payload, unit string
			ratios              []float64
		}{
			{"object-fractional-spelling", `{"pick":{"n":4611686018427387905.0,"unit":"two"},"ratios":[2,1]}`, "two", []float64{2, 1}},
			{"object-exponent-spelling", `{"pick":{"n":4.611686018427387905e18,"unit":"two"},"ratios":[3,1]}`, "two", []float64{3, 1}},
			{"array-spellings", `{"pick":{"n":4611686018427387904,"unit":"one"},"ratios":[2.0,1.0]}`, "one", []float64{2, 1}},
		}
		for _, tc := range passes {
			m := newConstrainedTextModel("cheap", tc.payload)
			f := Extract[structuredDoc](recipeStack(t, chains.PromptSet{}, m), "cheap", WithSchema(pinned))
			before := structuredDecodes.Load()
			got, err := f.Invoke(gohanctx(), nil)
			if err != nil {
				t.Fatalf("%s: Invoke = %v, want the structured enum value delivered", tc.name, err)
			}
			if got.Pick.Unit != tc.unit || !slices.Equal(got.Ratios, tc.ratios) {
				t.Errorf("%s: result = %+v, want unit %q and ratios %v", tc.name, got, tc.unit, tc.ratios)
			}
			if m.calls != 1 {
				t.Errorf("%s: model calls = %d, want the spelling match to skip repairs", tc.name, m.calls)
			}
			if got := structuredDecodes.Load() - before; got != 1 {
				t.Errorf("%s: typed decodes = %d, want the passing payload decoded once", tc.name, got)
			}
		}
	})

	t.Run("trailing-delimiter-refused", func(t *testing.T) {
		for _, tc := range []struct{ name, payload, want string }{
			{"extra-brace", `{"tier":2,"rate":1.5}}`, `$: invalid character '}' after top-level value`},
			{"extra-bracket", `{"tier":2,"rate":1.5}]`, `$: invalid character ']' after top-level value`},
		} {
			m := newConstrainedTextModel("cheap", tc.payload)
			f := Extract[pricedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
			before := pricedDecodes.Load()
			_, err := f.Invoke(gohanctx(), nil)
			if !errors.Is(err, types.ErrStructuredOutput) {
				t.Fatalf("%s: err = %v, want ErrStructuredOutput", tc.name, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err %q misses %q", tc.name, err.Error(), tc.want)
			}
			if m.calls != 2 {
				t.Errorf("%s: model calls = %d, want one call plus the repair", tc.name, m.calls)
			}
			if got := pricedDecodes.Load() - before; got != 0 {
				t.Errorf("%s: typed decodes = %d, want the trailing delimiter refused before any decode", tc.name, got)
			}
		}
	})
}
