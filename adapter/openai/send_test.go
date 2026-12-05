package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/conformance"
)

func proofCaps(mod func(*types.Caps)) types.Caps {
	caps := fixtureCaps(conformance.Fixture{Name: "proof", Kind: conformance.FixtureUsage})
	if mod != nil {
		mod(&caps)
	}
	return caps
}

func proofModel(t *testing.T, caps types.Caps, keys types.ProviderKeySource, tp *captureTransport) *openai.Provider {
	t.Helper()
	p, err := openai.New(openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.PlatformKey,
			Caps:    caps,
		},
		Keys:      keys,
		Transport: tp,
	})
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	return p
}

func priorityModel(t *testing.T, tp *captureTransport, field string) *openai.Provider {
	t.Helper()
	p, err := openai.New(openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.PlatformKey,
			Caps:    proofCaps(nil),
		},
		Keys:          simpleKeys(fixtureKeyID, fixtureToken),
		Transport:     tp,
		PriorityField: field,
	})
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	return p
}

func proofRequest(fixture string) types.ModelRequest {
	req := types.ModelRequest{
		Messages: []types.Message{
			{ID: "proof", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "proof probe"}}},
		},
	}
	req.Options.Extra = map[string]any{conformance.FixtureKey: fixture}
	return req
}

func collect(t *testing.T, m *openai.Provider, req types.ModelRequest) []types.ModelChunk {
	t.Helper()
	return collectIn(t, context.Background(), m, req)
}

func collectIn(t *testing.T, ctx context.Context, m *openai.Provider, req types.ModelRequest) []types.ModelChunk {
	t.Helper()
	var chunks []types.ModelChunk
	for chunk, err := range m.Generate(ctx, req) {
		if err != nil {
			t.Fatalf("stream failed: %v", err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

func drainErr(m *openai.Provider, req types.ModelRequest) error {
	for _, err := range m.Generate(context.Background(), req) {
		if err != nil {
			return err
		}
	}
	return nil
}

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) attrValues() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	var walk func(a slog.Attr)
	walk = func(a slog.Attr) {
		v := a.Value
		out = append(out, v.String())
		if v.Kind() == slog.KindAny {
			out = append(out, fmt.Sprintf("%+v", v.Any()))
		}
		if g := v.Group(); g != nil {
			for _, inner := range g {
				walk(inner)
			}
		}
	}
	for _, rec := range h.records {
		rec.Attrs(func(a slog.Attr) bool { walk(a); return true })
	}
	return out
}

func (h *captureHandler) droppedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, rec := range h.records {
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key == "gohan.cache.breakpoints_dropped" {
				n = int(a.Value.Int64())
			}
			return true
		})
	}
	return n
}

func withSlog(t *testing.T, h *captureHandler) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

type countTelemetry struct {
	counts map[string]int64
}

func newCountTelemetry() *countTelemetry {
	return &countTelemetry{counts: map[string]int64{}}
}

func (t *countTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (t *countTelemetry) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	t.counts[name] += n
}

func (t *countTelemetry) Record(context.Context, string, float64, ...types.Attr) {}

func lastUsage(t *testing.T, chunks []types.ModelChunk) *types.Usage {
	t.Helper()
	if len(chunks) == 0 {
		t.Fatal("no chunks streamed")
	}
	u := chunks[len(chunks)-1].Usage
	if u == nil {
		t.Fatal("no usage on final chunk")
	}
	return u
}

func TestExtraCollision(t *testing.T) {
	tp := &captureTransport{}
	p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
	req := proofRequest("extra collision")
	req.Options.Extra["max_tokens"] = 128
	var modelErr *types.ModelError
	for _, err := range p.Generate(context.Background(), req) {
		if err == nil {
			t.Fatal("governed extra key streamed a chunk")
		}
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
	}
	if modelErr.Class != types.ClassPermanent {
		t.Errorf("class %d, want permanent", modelErr.Class)
	}
	if modelErr.Code != "gohan.extra_governed_key" {
		t.Errorf("code %q, want gohan.extra_governed_key", modelErr.Code)
	}
	if !strings.Contains(modelErr.Error(), "max_tokens") {
		t.Errorf("error %q does not name the governed key", modelErr.Error())
	}
	if len(tp.requests) != 0 {
		t.Errorf("transport called %d times before refusal", len(tp.requests))
	}
}

func TestSchemaCapability(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)

	t.Run("refuses before send without constrained capability", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(func(c *types.Caps) { c.Constrained = false }), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("schema unsupported")
		req.Options.ResponseSchema = schema
		err := drainErr(p, req)
		if err == nil {
			t.Fatal("schema on an unconstrained profile streamed")
		}
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("class %d, want permanent", modelErr.Class)
		}
		if modelErr.Code != "output_schema_unsupported" {
			t.Errorf("code %q, want output_schema_unsupported", modelErr.Code)
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times before refusal", len(tp.requests))
		}
	})

	t.Run("emits response_format on a constrained profile", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage estimated")
		req.Options.ResponseSchema = schema
		collect(t, p, req)
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		var body struct {
			ResponseFormat map[string]any `json:"response_format"`
		}
		if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if body.ResponseFormat["type"] != "json_schema" {
			t.Errorf("response_format type %v, want json_schema", body.ResponseFormat["type"])
		}
		inner, ok := body.ResponseFormat["json_schema"].(map[string]any)
		if !ok {
			t.Fatalf("response_format carries no json_schema object: %v", body.ResponseFormat)
		}
		if inner["strict"] != true {
			t.Errorf("json_schema strict %v, want true", inner["strict"])
		}
		if _, ok := inner["schema"]; !ok {
			t.Errorf("json_schema carries no schema")
		}
	})
	t.Run("structured-output.openai-strict-response-format", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("strict response format")
		req.Options.ResponseSchema = schema
		collect(t, p, req)
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		var body struct {
			ResponseFormat map[string]any `json:"response_format"`
		}
		if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if body.ResponseFormat["type"] != "json_schema" {
			t.Errorf("response_format type %v, want json_schema", body.ResponseFormat["type"])
		}
		inner, ok := body.ResponseFormat["json_schema"].(map[string]any)
		if !ok {
			t.Fatalf("response_format carries no json_schema object: %v", body.ResponseFormat)
		}
		if inner["strict"] != true {
			t.Errorf("json_schema strict %v, want true", inner["strict"])
		}
		var sent any
		if err := json.Unmarshal(schema, &sent); err != nil {
			t.Fatalf("decode caller schema: %v", err)
		}
		if !reflect.DeepEqual(inner["schema"], sent) {
			t.Errorf("json_schema schema %v, want the caller schema %v", inner["schema"], sent)
		}
	})

	t.Run("structured-output.dynamic-schema-without-cap", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(func(c *types.Caps) { c.Constrained = false }), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("dynamic schema without cap")
		req.Options.ResponseSchema = schema
		err := drainErr(p, req)
		if err == nil {
			t.Fatal("schema on an unconstrained profile streamed")
		}
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("class %d, want permanent", modelErr.Class)
		}
		if !strings.Contains(modelErr.Error(), "constrained") {
			t.Errorf("error %q does not name the constrained mechanism", modelErr.Error())
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times before refusal", len(tp.requests))
		}
	})

	t.Run("structured-output.strict-schema", func(t *testing.T) {
		marked := json.RawMessage(`{"strict":true,"type":"object","additionalProperties":false,"required":["q"],"properties":{"q":{"type":"string"}}}`)
		unmarked := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)

		t.Run("marks a strict tool on a profile without constrained capability", func(t *testing.T) {
			tp := &captureTransport{}
			p := proofModel(t, proofCaps(func(c *types.Caps) { c.Constrained = false }), simpleKeys(fixtureKeyID, fixtureToken), tp)
			req := proofRequest("strict tool without constrained capability")
			req.Tools = []types.ToolSpec{{Name: "lookup", Description: "find records", Schema: marked}}
			collect(t, p, req)
			if len(tp.requests) != 1 {
				t.Fatalf("transport called %d times, want 1", len(tp.requests))
			}
			var body struct {
				Tools []struct {
					Function map[string]any `json:"function"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			if len(body.Tools) != 1 {
				t.Fatalf("sent %d tools, want 1", len(body.Tools))
			}
			if body.Tools[0].Function["strict"] != true {
				t.Errorf("function strict %v, want true", body.Tools[0].Function["strict"])
			}
			var sent any
			if err := json.Unmarshal(marked, &sent); err != nil {
				t.Fatalf("decode caller schema: %v", err)
			}
			if !reflect.DeepEqual(body.Tools[0].Function["parameters"], sent) {
				t.Errorf("parameters %v, want the caller schema %v", body.Tools[0].Function["parameters"], sent)
			}
		})

		t.Run("sends unmarked and nil schemas without the strict key", func(t *testing.T) {
			tp := &captureTransport{}
			p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
			req := proofRequest("unmarked strict schemas")
			req.Tools = []types.ToolSpec{{Name: "plain", Schema: unmarked}, {Name: "bare"}}
			collect(t, p, req)
			if len(tp.requests) != 1 {
				t.Fatalf("transport called %d times, want 1", len(tp.requests))
			}
			var body struct {
				Tools []struct {
					Function map[string]any `json:"function"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			if len(body.Tools) != 2 {
				t.Fatalf("sent %d tools, want 2", len(body.Tools))
			}
			for i, name := range []string{"plain", "bare"} {
				if _, ok := body.Tools[i].Function["strict"]; ok {
					t.Errorf("tool %s carries a strict key", name)
				}
			}
		})

		t.Run("refuses an over-deep marked schema before transport", func(t *testing.T) {
			tp := &captureTransport{}
			p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
			deep := json.RawMessage(`{"strict":true,"type":"object","additionalProperties":false,"required":["l1"],"properties":{"l1":{"type":"object","additionalProperties":false,"required":["l2"],"properties":{"l2":{"type":"object","additionalProperties":false,"required":["l3"],"properties":{"l3":{"type":"object","additionalProperties":false,"required":["l4"],"properties":{"l4":{"type":"object","additionalProperties":false,"required":[]}}}}}}}}}`)
			req := proofRequest("over-deep strict schema")
			req.Tools = []types.ToolSpec{{Name: "deep", Schema: deep}}
			err := drainErr(p, req)
			if err == nil {
				t.Fatal("over-deep strict schema streamed")
			}
			var modelErr *types.ModelError
			if !errors.As(err, &modelErr) {
				t.Fatalf("error is %T, want *ModelError", err)
			}
			if modelErr.Class != types.ClassPermanent {
				t.Errorf("class %d, want permanent", modelErr.Class)
			}
			if !strings.Contains(modelErr.Error(), "properties.l1.properties.l2.properties.l3.properties.l4") {
				t.Errorf("error %q does not name the deep path", modelErr.Error())
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times before refusal", len(tp.requests))
			}
		})
	})
}

func TestCacheModes(t *testing.T) {
	cacheBreakMessage := func() types.Message {
		return types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}}
	}
	const marker = "gohan:cache_breakpoint"

	markers := func(t *testing.T, req capturedRequest) []int {
		t.Helper()
		var at []int
		for i, msg := range req.Messages {
			if msg["role"] == "system" && msg["content"] == marker {
				at = append(at, i)
			}
		}
		return at
	}

	t.Run("explicit maps breakpoints in order and drops the rest", func(t *testing.T) {
		h := &captureHandler{}
		withSlog(t, h)
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(func(c *types.Caps) {
			c.Cache = types.CacheExplicit
			c.CacheBreakpoints = 2
		}), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("cache breakpoints")
		req.Messages = append(req.Messages, cacheBreakMessage(), cacheBreakMessage(), cacheBreakMessage())
		u := lastUsage(t, collect(t, p, req))
		if u.CacheWriteTokens != 12 {
			t.Errorf("CacheWriteTokens %d, want 12", u.CacheWriteTokens)
		}
		at := markers(t, tp.requests[0])
		if len(at) != 2 {
			t.Fatalf("%d cache markers in the outgoing body, want 2", len(at))
		}
		if at[0] >= at[1] {
			t.Errorf("cache markers out of order: %v", at)
		}
		if n := h.droppedCount(); n != 1 {
			t.Errorf("gohan.cache.breakpoints_dropped %d, want 1", n)
		}
	})

	t.Run("auto drops breakpoints and fills cached input", func(t *testing.T) {
		h := &captureHandler{}
		withSlog(t, h)
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheAuto }), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Messages = append(req.Messages, cacheBreakMessage(), cacheBreakMessage(), cacheBreakMessage())
		u := lastUsage(t, collect(t, p, req))
		if u.CachedInputTokens != 20 {
			t.Errorf("CachedInputTokens %d, want 20", u.CachedInputTokens)
		}
		if u.CacheWriteTokens != 0 {
			t.Errorf("CacheWriteTokens %d, want 0 under auto caching", u.CacheWriteTokens)
		}
		if at := markers(t, tp.requests[0]); len(at) != 0 {
			t.Errorf("auto caching emitted %d cache markers, want none", len(at))
		}
		if n := h.droppedCount(); n != 3 {
			t.Errorf("gohan.cache.breakpoints_dropped %d, want 3", n)
		}
	})

	t.Run("none drops breakpoints and reports no cache writes", func(t *testing.T) {
		h := &captureHandler{}
		withSlog(t, h)
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheNone }), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage estimated")
		req.Messages = append(req.Messages, cacheBreakMessage(), cacheBreakMessage())
		u := lastUsage(t, collect(t, p, req))
		if u.CacheWriteTokens != 0 {
			t.Errorf("CacheWriteTokens %d, want 0 under no caching", u.CacheWriteTokens)
		}
		if at := markers(t, tp.requests[0]); len(at) != 0 {
			t.Errorf("no caching emitted %d cache markers, want none", len(at))
		}
	})

	t.Run("model.openai-cache-break-drop-counted", func(t *testing.T) {
		h := &captureHandler{}
		withSlog(t, h)
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("cache breakpoints")
		for range 6 {
			req.Messages = append(req.Messages, cacheBreakMessage())
		}
		tel := newCountTelemetry()
		lastUsage(t, collectIn(t, types.WithTelemetry(t.Context(), tel), p, req))
		at := markers(t, tp.requests[0])
		if len(at) != 4 {
			t.Fatalf("%d cache markers in the outgoing body, want 4", len(at))
		}
		if at[0] >= at[1] || at[1] >= at[2] || at[2] >= at[3] {
			t.Errorf("cache markers out of order: %v", at)
		}
		if got := tel.counts["gohan.cache.breakpoints_dropped"]; got != 2 {
			t.Errorf("telemetry gohan.cache.breakpoints_dropped %d, want 2", got)
		}
		if n := h.droppedCount(); n != 2 {
			t.Errorf("gohan.cache.breakpoints_dropped %d, want 2", n)
		}

		h = &captureHandler{}
		withSlog(t, h)
		tp = &captureTransport{}
		p = proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req = proofRequest("cache breakpoints")
		for range 3 {
			req.Messages = append(req.Messages, cacheBreakMessage())
		}
		tel = newCountTelemetry()
		lastUsage(t, collectIn(t, types.WithTelemetry(t.Context(), tel), p, req))
		if at := markers(t, tp.requests[0]); len(at) != 3 {
			t.Errorf("%d cache markers in the outgoing body, want 3", len(at))
		}
		if got := tel.counts["gohan.cache.breakpoints_dropped"]; got != 0 {
			t.Errorf("telemetry gohan.cache.breakpoints_dropped %d, want 0", got)
		}
	})
}

func TestPriorityEncoding(t *testing.T) {
	t.Run("model.openai-priority-encoded", func(t *testing.T) {
		tp := &captureTransport{}
		p := priorityModel(t, tp, "priority")
		temp := 0.4
		req := proofRequest("usage reported")
		req.Options.Priority = 7
		req.Options.MaxTokens = 512
		req.Options.Temperature = &temp
		collect(t, p, req)
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		var body map[string]any
		if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if body["priority"] != float64(7) {
			t.Errorf("top-level priority %v, want 7", body["priority"])
		}
		if _, ok := body["extra_body"]; ok {
			t.Errorf("body still carries extra_body: %v", body["extra_body"])
		}
		if body["model"] != fixtureVersion {
			t.Errorf("model %v, want %q", body["model"], fixtureVersion)
		}
		if body["max_tokens"] != float64(512) {
			t.Errorf("max_tokens %v, want 512", body["max_tokens"])
		}
		if body["temperature"] != temp {
			t.Errorf("temperature %v, want %v", body["temperature"], temp)
		}
		msgs, ok := body["messages"].([]any)
		if !ok || len(msgs) == 0 {
			t.Fatalf("messages %v, want the proof message", body["messages"])
		}
	})

	t.Run("model.openai-priority-field-missing", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Options.Priority = 7
		err := drainErr(p, req)
		if err == nil {
			t.Fatal("priority without a configured field streamed")
		}
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("class %d, want permanent", modelErr.Class)
		}
		if modelErr.Provider != fixtureProfile {
			t.Errorf("provider %q, want %q", modelErr.Provider, fixtureProfile)
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times before refusal", len(tp.requests))
		}
	})

	t.Run("model.openai-priority-field-collision", func(t *testing.T) {
		tp := &captureTransport{}
		p := priorityModel(t, tp, "max_tokens")
		req := proofRequest("usage reported")
		req.Options.Priority = 7
		err := drainErr(p, req)
		if err == nil {
			t.Fatal("adapter-owned priority field streamed")
		}
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("class %d, want permanent", modelErr.Class)
		}
		if !strings.Contains(modelErr.Error(), "max_tokens") {
			t.Errorf("error %q does not name the configured field", modelErr.Error())
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times before refusal", len(tp.requests))
		}

		tp = &captureTransport{}
		p = priorityModel(t, tp, "priority_hint")
		req = proofRequest("usage reported")
		req.Options.Priority = 7
		req.Options.Extra["priority_hint"] = "high"
		err = drainErr(p, req)
		if err == nil {
			t.Fatal("extra-colliding priority field streamed")
		}
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("class %d, want permanent", modelErr.Class)
		}
		if !strings.Contains(modelErr.Error(), "priority_hint") {
			t.Errorf("error %q does not name the configured field", modelErr.Error())
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times before refusal", len(tp.requests))
		}
	})
}

func TestMetadataCostTags(t *testing.T) {
	t.Run("model.cost-tags-forwarded-as-metadata", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Metadata.CostTags = types.CostTags{
			Feature:     "search",
			Environment: "prod",
			CostCenter:  "cc-9",
		}
		collect(t, p, req)
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		var body struct {
			Metadata map[string]any `json:"metadata"`
		}
		if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		want := map[string]any{"feature": "search", "environment": "prod", "cost_center": "cc-9"}
		if !reflect.DeepEqual(body.Metadata, want) {
			t.Errorf("metadata %v, want %v", body.Metadata, want)
		}
	})

	t.Run("zero cost tags send no metadata", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		collect(t, p, proofRequest("usage reported"))
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		var body map[string]any
		if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		if _, ok := body["metadata"]; ok {
			t.Errorf("zero cost tags produced a metadata entry: %v", body["metadata"])
		}
	})
}

func TestProviderToolCalls(t *testing.T) {
	tp := &captureTransport{}
	p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
	req := proofRequest("provider tools")
	req.Tools = []types.ToolSpec{{Name: "web_search", Executor: types.ByProvider}}
	chunks := collect(t, p, req)
	var toolUses int
	var previews []types.ModelChunk
	for _, chunk := range chunks {
		if chunk.ToolUse == nil {
			continue
		}
		if chunk.Kind == types.DeltaToolArgs {
			previews = append(previews, chunk)
			continue
		}
		if len(chunk.ToolUse.Args) > 0 {
			toolUses++
		}
	}
	if toolUses != 2 {
		t.Errorf("%d complete tool-use chunks streamed, want 2", toolUses)
	}
	if len(previews) != 2 {
		t.Errorf("%d argument previews streamed, want one per argument fragment", len(previews))
	} else {
		wantID := []string{"call-1", "call-2"}
		for i, pv := range previews {
			if pv.ToolUse.ID != wantID[i] || pv.ToolUse.Name != "web_search" {
				t.Errorf("preview %d lost its call identity (%v), want %s on web_search", i, pv.ToolUse, wantID[i])
			}
			if args := strings.TrimSpace(string(pv.ToolUse.Args)); args != "" {
				t.Errorf("preview %d carried executable args %q; a preview stays identity-only", i, args)
			}
		}
	}
	u := lastUsage(t, chunks)
	if u.ProviderToolCalls["web_search"] != 2 {
		t.Errorf("ProviderToolCalls %v, want web_search=2", u.ProviderToolCalls)
	}
}

func TestRetryAfterPropagationAndRawFidelity(t *testing.T) {
	t.Run("retry-after reaches the model error", func(t *testing.T) {
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), &captureTransport{})
		err := drainErr(p, proofRequest("rate limited with retry after"))
		if err == nil {
			t.Fatal("rate limited response was swallowed")
		}
		var modelErr *types.ModelError
		if !errors.As(err, &modelErr) {
			t.Fatalf("error is %T, want *ModelError", err)
		}
		if modelErr.Class != types.ClassRateLimited {
			t.Errorf("class %d, want rate limited", modelErr.Class)
		}
		if modelErr.RetryAfter != 7e9 {
			t.Errorf("RetryAfter %s, want 7s", modelErr.RetryAfter)
		}
	})

	t.Run("raw block re-sends unchanged to the same provider", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("raw round trip")
		raw := map[string]any{"acme_kind": "trace"}
		req.Messages = append(req.Messages, types.Message{
			Role:   types.RoleAssistant,
			Blocks: []types.Block{types.Raw{Provider: fixtureProfile, Value: raw}},
		})
		collect(t, p, req)
		if len(tp.requests) != 1 {
			t.Fatalf("transport called %d times, want 1", len(tp.requests))
		}
		for _, msg := range tp.requests[0].Messages {
			if msg["acme_kind"] == "trace" {
				return
			}
		}
		t.Errorf("outgoing body carries no unchanged raw block: %v", tp.requests[0].Messages)
	})
}

func TestBlobProviderID(t *testing.T) {
	imageWithID := types.Image{
		MIME: "image/png",
		Blob: types.Blob{Ref: "r1", Provider: fixtureProfile, ProviderID: "file-9"},
	}
	contentOf := func(t *testing.T, tp *captureTransport) string {
		t.Helper()
		if len(tp.requests) == 0 {
			t.Fatal("transport was not called")
		}
		last := tp.requests[0].Messages[len(tp.requests[0].Messages)-1]
		raw, err := json.Marshal(last["content"])
		if err != nil {
			t.Fatalf("marshal content: %v", err)
		}
		return string(raw)
	}

	t.Run("provider-id-replaces-bytes", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{imageWithID}})
		collect(t, p, req)
		content := contentOf(t, tp)
		if !strings.Contains(content, "file-9") {
			t.Errorf("outgoing body carries no provider id: %s", content)
		}
		if strings.Contains(content, "base64") {
			t.Errorf("outgoing body inlined bytes despite the provider id: %s", content)
		}
	})

	t.Run("bytes-fallback-without-id", func(t *testing.T) {
		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{MIME: "image/png", Data: []byte{1, 2, 3}},
		}})
		collect(t, p, req)
		content := contentOf(t, tp)
		if !strings.Contains(content, "data:image/png;base64,AQID") {
			t.Errorf("outgoing body carries no inline bytes: %s", content)
		}
	})

	t.Run("model.openai-unresolved-blob-refused", func(t *testing.T) {
		for _, tc := range []struct {
			kind  string
			block types.Block
		}{
			{"image", types.Image{MIME: "image/png"}},
			{"audio", types.Audio{MIME: "audio/wav"}},
			{"file", types.File{MIME: "application/pdf", Name: "brief.pdf"}},
		} {
			t.Run(tc.kind, func(t *testing.T) {
				tp := &captureTransport{}
				p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
				req := proofRequest("usage reported")
				req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{tc.block}})
				err := drainErr(p, req)
				if err == nil {
					t.Fatalf("%s block with neither id nor data streamed", tc.kind)
				}
				var modelErr *types.ModelError
				if !errors.As(err, &modelErr) {
					t.Fatalf("error is %T, want *ModelError", err)
				}
				if modelErr.Class != types.ClassPermanent {
					t.Errorf("class %d, want permanent", modelErr.Class)
				}
				if modelErr.Provider != fixtureProfile {
					t.Errorf("provider %q, want %q", modelErr.Provider, fixtureProfile)
				}
				if !strings.Contains(modelErr.Error(), tc.kind) || !strings.Contains(modelErr.Error(), "neither provider id nor data") {
					t.Errorf("error %q does not name the %s kind and its absence", modelErr.Error(), tc.kind)
				}
				if len(tp.requests) != 0 {
					t.Errorf("transport called %d times before refusal", len(tp.requests))
				}
			})
		}
	})
}

// nativeFlowAssemble joins the conversation history with the turn input;
// the flow's static model options merge onto the request after it.
func nativeFlowAssemble(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
	return types.ModelRequest{
		Messages: append(append([]types.Message{}, in.History...), in.Input...),
		Metadata: types.RequestMetadata{CostTags: in.Run.CostTags},
	}, nil
}

// nativeWireServer answers every model call with one finished text turn and
// records each request body the flow sent.
type nativeWireServer struct {
	mu     sync.Mutex
	bodies [][]byte
	server *httptest.Server
}

func (w *nativeWireServer) calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.bodies)
}

func (w *nativeWireServer) lastBody(t *testing.T) map[string]any {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.bodies) == 0 {
		t.Fatalf("the flow sent no request bodies")
	}
	var body map[string]any
	if err := json.Unmarshal(w.bodies[len(w.bodies)-1], &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	return body
}

// runStaticTurn builds one static native flow over the recording endpoint
// and runs a single user turn under ctx, returning the terminal send error.
func runStaticTurn(t *testing.T, spec gohan.NativeSpec, ctx context.Context) (*nativeWireServer, error) {
	t.Helper()
	wire := &nativeWireServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/chat/completions", func(wr http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(wr, err.Error(), http.StatusBadRequest)
			return
		}
		wire.mu.Lock()
		wire.bodies = append(wire.bodies, body)
		wire.mu.Unlock()
		wr.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(wr, sse(textFrame("done"), finishFrame("stop", usageTotals), sseDone))
	})
	wire.server = httptest.NewServer(mux)
	t.Cleanup(wire.server.Close)
	p, err := openai.New(openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.PlatformKey,
			Caps:    proofCaps(nil),
		},
		Keys:      simpleKeys(fixtureKeyID, fixtureToken),
		Transport: wire.server.Client(),
		Endpoint:  wire.server.URL,
	})
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}),
		gohan.WithModels(p),
		gohan.WithLimits(spec.Request.Name, wireRunLimits()),
		gohan.WithNativeAgent(spec),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	conv, err := gohan.NewNativeConversation(stack, spec.Request.Name,
		gohan.WithConversationRuns(stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(types.RunInfoFrom),
		)),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var sendErr error
	for _, err := range conv.Send(ctx, "s-native-wire", userMsg("run the flow")) {
		if err != nil {
			sendErr = err
			break
		}
	}
	return wire, sendErr
}

func TestExtraMetadataCollision(t *testing.T) {
	t.Run("model.extra-metadata-collision", func(t *testing.T) {
		assertRefusal := func(t *testing.T, tp *captureTransport, err error) {
			t.Helper()
			var modelErr *types.ModelError
			if !errors.As(err, &modelErr) {
				t.Fatalf("metadata extra yielded %v, want a *ModelError", err)
			}
			if modelErr.Class != types.ClassPermanent {
				t.Errorf("class %d, want permanent", modelErr.Class)
			}
			if !strings.Contains(modelErr.Error(), "metadata") {
				t.Errorf("error %q does not name the reserved entry", modelErr.Error())
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times before refusal", len(tp.requests))
			}
		}

		tp := &captureTransport{}
		p := proofModel(t, proofCaps(nil), simpleKeys(fixtureKeyID, fixtureToken), tp)
		req := proofRequest("usage reported")
		req.Options.Extra["metadata"] = map[string]any{"tenant": "acme-1"}
		assertRefusal(t, tp, drainErr(p, req))

		static := gohan.NativeSpec{
			Request:      gohan.FlowRequest{Name: "agent"},
			Profile:      fixtureProfile,
			ModelOptions: types.ModelOptions{Extra: map[string]any{"metadata": map[string]any{"tenant": "acme-1"}}},
			Assemble:     nativeFlowAssemble,
		}
		wire, sendErr := runStaticTurn(t, static, types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u1"}))
		var modelErr *types.ModelError
		if !errors.As(sendErr, &modelErr) {
			t.Fatalf("static metadata flow yielded %v, want a *ModelError", sendErr)
		}
		if modelErr.Class != types.ClassPermanent {
			t.Errorf("static flow class %d, want permanent", modelErr.Class)
		}
		if !strings.Contains(modelErr.Error(), "metadata") {
			t.Errorf("static flow error %q does not name the reserved entry", modelErr.Error())
		}
		if got := wire.calls(); got != 0 {
			t.Errorf("endpoint received %d requests for a refused static flow, want 0", got)
		}

		tagged := gohan.NativeSpec{
			Request:  gohan.FlowRequest{Name: "agent"},
			Profile:  fixtureProfile,
			Assemble: nativeFlowAssemble,
		}
		taggedCtx := types.WithRunInfo(
			types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u1"}),
			types.RunInfo{CostTags: types.CostTags{Feature: "search", Environment: "prod", CostCenter: "cc-9"}},
		)
		wire, sendErr = runStaticTurn(t, tagged, taggedCtx)
		if sendErr != nil {
			t.Fatalf("cost-tagged flow failed: %v", sendErr)
		}
		if got := wire.calls(); got != 1 {
			t.Fatalf("endpoint received %d requests, want 1", got)
		}
		body := wire.lastBody(t)
		meta, ok := body["metadata"].(map[string]any)
		if !ok {
			t.Fatalf("body metadata %v, want the run's cost-tag entry", body["metadata"])
		}
		want := map[string]any{"feature": "search", "environment": "prod", "cost_center": "cc-9"}
		if !reflect.DeepEqual(meta, want) {
			t.Errorf("body metadata %v, want only the run's cost tags %v; the caller's metadata value must never ride along", meta, want)
		}
	})
}
