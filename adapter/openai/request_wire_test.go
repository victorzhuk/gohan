package openai_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// wireGatewayCaps declares the floor every endpoint needs and nothing
// else: an OpenAI-compatible gateway with no tools, no constrained
// output, no cache and no temperature.
func wireGatewayCaps() types.Caps {
	return types.Caps{
		Streaming: true,
		Fidelity: map[types.BlockKind]types.Fidelity{
			types.KindText:       types.Preserved,
			types.KindToolUse:    types.Preserved,
			types.KindToolResult: types.Preserved,
		},
	}
}

func wireMaxTokensField(field string) func(*openai.Config) {
	return func(cfg *openai.Config) { cfg.MaxTokensField = field }
}

// wireBody decodes the single captured request body.
func wireBody(t *testing.T, tp *captureTransport) map[string]any {
	t.Helper()
	if len(tp.requests) != 1 {
		t.Fatalf("transport called %d times, want 1", len(tp.requests))
	}
	var body map[string]any
	if err := json.Unmarshal(tp.requests[0].Body, &body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	return body
}

// wireStreamingKeys asserts the two keys the adapter owns on every body.
func wireStreamingKeys(t *testing.T, body map[string]any) {
	t.Helper()
	if body["stream"] != true {
		t.Errorf("stream %v, want true", body["stream"])
	}
	opts, ok := body["stream_options"].(map[string]any)
	if !ok {
		t.Fatalf("stream_options %v, want an object", body["stream_options"])
	}
	if opts["include_usage"] != true {
		t.Errorf("stream_options.include_usage %v, want true", opts["include_usage"])
	}
}

// wireRunLimits is the limit baseline the flows resolve under at Build.
func wireRunLimits() types.RunLimits {
	return types.RunLimits{
		MaxTurns:            1 << 20,
		MaxToolCalls:        1 << 20,
		MaxCost:             1e9,
		MaxWallClock:        time.Hour,
		SoftRatio:           0.8,
		MaxDepth:            16,
		MaxParallelChildren: 64,
		MaxParallelTools:    16,
	}
}

type wireWitness struct {
	sse atomic.Int32
	raw atomic.Int32
}

// wireWitnessServer answers one JSON body unless the outgoing request
// carries both streaming keys, and SSE with a terminal usage block only
// then: a real endpoint refuses a chat-completions call that never asks
// for a stream.
func wireWitnessServer(t *testing.T) (*httptest.Server, *wireWitness) {
	t.Helper()
	w := &wireWitness{}
	handler := func(wr http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(wr, err.Error(), http.StatusBadRequest)
			return
		}
		var parsed struct {
			Stream        bool           `json:"stream"`
			StreamOptions map[string]any `json:"stream_options"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			http.Error(wr, err.Error(), http.StatusBadRequest)
			return
		}
		if !parsed.Stream || parsed.StreamOptions["include_usage"] != true {
			w.raw.Add(1)
			wr.Header().Set("Content-Type", "application/json")
			wr.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(wr).Encode(map[string]any{
				"error": map[string]any{"message": "streaming is required"},
			})
			return
		}
		w.sse.Add(1)
		wr.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := wr.(http.Flusher)
		for _, frame := range []string{
			`{"model":"served-1","choices":[{"index":0,"delta":{"role":"assistant","content":"hel"}}]}`,
			`{"model":"served-1","choices":[{"index":0,"delta":{"content":"lo"}}]}`,
			`{"model":"served-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":30}}`,
			"[DONE]",
		} {
			_, _ = fmt.Fprintf(wr, "data: %s\n\n", frame)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	ts := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(ts.Close)
	return ts, w
}

func TestStreamRequestWire(t *testing.T) {
	t.Run("model.openai-stream-request-fields", func(t *testing.T) {
		for _, tc := range []struct {
			label string
			caps  types.Caps
		}{
			{"native openai profile", proofCaps(nil)},
			{"gateway profile without extra caps", wireGatewayCaps()},
		} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, func(cfg *openai.Config) { cfg.Profile.Caps = tc.caps })
			collect(t, p, proofRequest("usage estimated"))
			wireStreamingKeys(t, wireBody(t, tp))
		}
		for _, key := range []string{"stream", "stream_options"} {
			p := wireProvider(t, &captureTransport{}, nil)
			spec := gohan.NativeSpec{
				Request:      gohan.FlowRequest{Name: "agent", Structured: true},
				Profile:      fixtureProfile,
				ModelOptions: types.ModelOptions{Extra: map[string]any{key: true}},
			}
			_, err := gohan.Build(gohan.WithModels(p), gohan.WithNativeAgent(spec), gohan.WithLimitBaseline(wireRunLimits()))
			var collision types.ErrExtraGovernedKey
			if !errors.As(err, &collision) || collision.Key != key {
				t.Fatalf("Build error = %v, want governed %q collision", err, key)
			}
		}
		for _, key := range []string{"stream", "stream_options"} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, nil)
			req := proofRequest("usage estimated")
			req.Options.Extra[key] = true
			err := drainErr(p, req)
			var modelErr *types.ModelError
			if !errors.As(err, &modelErr) || modelErr.Class != types.ClassPermanent {
				t.Fatalf("per-call extra %q yielded %v, want a permanent *ModelError before transport", key, err)
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times before refusal", len(tp.requests))
			}
		}
	})

	t.Run("model.openai-stream-wire-witness", func(t *testing.T) {
		ts, w := wireWitnessServer(t)
		p := wireProvider(t, ts.Client(), func(cfg *openai.Config) { cfg.Endpoint = ts.URL })
		chunks := collect(t, p, proofRequest("usage estimated"))
		var text strings.Builder
		for _, chunk := range chunks {
			if chunk.Kind == types.DeltaText {
				text.WriteString(chunk.Delta)
			}
		}
		if text.String() != "hello" {
			t.Errorf("streamed text %q, want hello", text.String())
		}
		u := lastUsage(t, chunks)
		if u.InputTokens != 100 || u.OutputTokens != 30 {
			t.Errorf("wire usage %d/%d, want 100/30", u.InputTokens, u.OutputTokens)
		}
		if u.Estimated {
			t.Error("wire usage reported as estimated, want the authoritative totals")
		}
		if got := w.sse.Load(); got != 1 {
			t.Errorf("%d SSE responses served, want 1", got)
		}
		if got := w.raw.Load(); got != 0 {
			t.Errorf("%d non-streaming JSON responses served, want 0", got)
		}
	})
}

func TestTokenLimitWire(t *testing.T) {
	t.Run("model.openai-token-limit-field", func(t *testing.T) {
		tp := &captureTransport{}
		p := wireProvider(t, tp, nil)
		req := proofRequest("usage estimated")
		req.Options.MaxTokens = 512
		collect(t, p, req)
		body := wireBody(t, tp)
		if body["max_tokens"] != float64(512) {
			t.Errorf("max_tokens %v, want 512", body["max_tokens"])
		}
		if _, ok := body["max_completion_tokens"]; ok {
			t.Errorf("default build emitted max_completion_tokens: %v", body["max_completion_tokens"])
		}

		tp = &captureTransport{}
		p = wireProvider(t, tp, wireMaxTokensField("max_completion_tokens"))
		optIn := proofRequest("usage estimated")
		optIn.Options.MaxTokens = 512
		collect(t, p, optIn)
		body = wireBody(t, tp)
		if body["max_completion_tokens"] != float64(512) {
			t.Errorf("max_completion_tokens %v, want 512", body["max_completion_tokens"])
		}
		if _, ok := body["max_tokens"]; ok {
			t.Errorf("opt-in build emitted max_tokens: %v", body["max_tokens"])
		}

		if _, err := openai.New(openai.Config{
			Profile: types.ModelProfile{
				Name:    fixtureProfile,
				Version: fixtureVersion,
				Keys:    types.PlatformKey,
				Caps:    proofCaps(nil),
			},
			Keys:           simpleKeys(fixtureKeyID, fixtureToken),
			Transport:      &captureTransport{},
			MaxTokensField: "max_input_tokens",
		}); err == nil {
			t.Fatal("construction accepted an unsupported max tokens field")
		} else if !strings.Contains(err.Error(), "max_input_tokens") {
			t.Errorf("construction error %q does not name the rejected value", err.Error())
		}

		for _, field := range []string{"", "max_completion_tokens"} {
			for _, spelling := range []string{"max_tokens", "max_completion_tokens"} {
				tp := &captureTransport{}
				p := wireProvider(t, tp, wireMaxTokensField(field))
				req := proofRequest("usage estimated")
				req.Options.Extra[spelling] = 64
				err := drainErr(p, req)
				var modelErr *types.ModelError
				if !errors.As(err, &modelErr) {
					t.Fatalf("extra %q under field %q yielded %v, want a *ModelError", spelling, field, err)
				}
				if modelErr.Class != types.ClassPermanent {
					t.Errorf("class %d, want permanent", modelErr.Class)
				}
				if len(tp.requests) != 0 {
					t.Errorf("transport called %d times before refusal", len(tp.requests))
				}
			}
		}
	})

	t.Run("rejects multi-choice extra n", func(t *testing.T) {
		for _, n := range []any{2, 0, -1, 1.5, "1", nil} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, nil)
			req := proofRequest("usage estimated")
			req.Options.Extra["n"] = n
			err := drainErr(p, req)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok || me.Class != types.ClassPermanent {
				t.Fatalf("extra n=%v yielded %v, want a permanent refusal", n, err)
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times before refusal", len(tp.requests))
			}
		}
		tp := &captureTransport{}
		p := wireProvider(t, tp, nil)
		req := proofRequest("usage estimated")
		req.Options.Extra["n"] = 1
		collect(t, p, req)
		if got := wireBody(t, tp)["n"]; got != float64(1) {
			t.Errorf("extra n=1 encoded %v, want 1", got)
		}
	})

	t.Run("inline audio plain base64 and format", func(t *testing.T) {
		for _, tc := range []struct {
			mime, format string
		}{
			{"audio/wav", "wav"},
			{"audio/mpeg", "mp3"},
			{"audio/mp3", "mp3"},
		} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, nil)
			req := proofRequest("usage estimated")
			req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{
				types.Audio{MIME: tc.mime, Data: []byte{1, 2, 3}},
			}})
			collect(t, p, req)
			raw, err := json.Marshal(wireBody(t, tp)["messages"])
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"data":"AQID"`) || !strings.Contains(string(raw), `"format":"`+tc.format+`"`) {
				t.Errorf("audio %s encoded %s, want plain base64 with format %s", tc.mime, raw, tc.format)
			}
			if strings.Contains(string(raw), "data:") {
				t.Errorf("audio %s encoded a data URI: %s", tc.mime, raw)
			}
		}
		for _, mime := range []string{"audio/webm", "audio/ogg", "audio/flac", "text/plain"} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, nil)
			req := proofRequest("usage estimated")
			req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{
				types.Audio{MIME: mime, Data: []byte{1, 2, 3}},
			}})
			err := drainErr(p, req)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok || me.Class != types.ClassPermanent {
				t.Fatalf("audio MIME %s yielded %v, want a permanent refusal", mime, err)
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times for unsupported MIME %s", len(tp.requests), mime)
			}
		}
		tp := &captureTransport{}
		p := wireProvider(t, tp, nil)
		req := proofRequest("usage estimated")
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Audio{MIME: "audio/wav", Blob: types.Blob{Ref: "r1", ProviderID: "file-1"}},
		}})
		err := drainErr(p, req)
		if me, ok := errors.AsType[*types.ModelError](err); !ok || me.Class != types.ClassPermanent {
			t.Fatalf("audio provider id yielded %v, want a permanent refusal", err)
		}
	})

	t.Run("model.openai-token-limit-collisions", func(t *testing.T) {
		for _, field := range []string{"", "max_completion_tokens"} {
			for _, spelling := range []string{"max_tokens", "max_completion_tokens"} {
				p := wireProvider(t, &captureTransport{}, wireMaxTokensField(field))
				spec := gohan.NativeSpec{
					Request:      gohan.FlowRequest{Name: "agent", Structured: true},
					Profile:      fixtureProfile,
					ModelOptions: types.ModelOptions{Extra: map[string]any{spelling: 1}},
				}
				_, err := gohan.Build(gohan.WithModels(p), gohan.WithNativeAgent(spec), gohan.WithLimitBaseline(wireRunLimits()))
				var collision types.ErrExtraGovernedKey
				if !errors.As(err, &collision) || collision.Key != spelling {
					t.Fatalf("Build error = %v, want governed %q collision under field %q", err, spelling, field)
				}

				tp := &captureTransport{}
				p = wireProvider(t, tp, wireMaxTokensField(field))
				req := proofRequest("usage estimated")
				req.Options.Extra[spelling] = 64
				err = drainErr(p, req)
				var modelErr *types.ModelError
				if !errors.As(err, &modelErr) || modelErr.Class != types.ClassPermanent {
					t.Fatalf("per-call extra %q under field %q yielded %v, want a permanent *ModelError", spelling, field, err)
				}
				if len(tp.requests) != 0 {
					t.Errorf("transport called %d times before refusal", len(tp.requests))
				}
			}
		}
		for _, spelling := range []string{"max_tokens", "max_completion_tokens"} {
			tp := &captureTransport{}
			p := wireProvider(t, tp, func(cfg *openai.Config) { cfg.PriorityField = spelling })
			err := drainErr(p, proofRequest("usage estimated"))
			var modelErr *types.ModelError
			if !errors.As(err, &modelErr) || modelErr.Class != types.ClassPermanent {
				t.Fatalf("priority field %q yielded %v, want a permanent refusal in body assembly", spelling, err)
			}
			if !strings.Contains(modelErr.Error(), spelling) {
				t.Errorf("error %q does not name the configured field", modelErr.Error())
			}
			if len(tp.requests) != 0 {
				t.Errorf("transport called %d times before refusal", len(tp.requests))
			}
		}
	})
}
