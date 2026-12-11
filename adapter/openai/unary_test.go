package openai_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

func TestUnaryCompletion(t *testing.T) {
	t.Run("model.openai-unary-completion", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["stream"] != false || body["stream_options"] != nil || body["tools"] != nil || body["response_format"] != nil {
				t.Errorf("unexpected unary request: %v", body)
			}
			_, _ = fmt.Fprint(w, `{"model":"served","choices":[{"message":{"content":"result"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`)
		}))
		defer server.Close()
		model := unaryModel(t, server)
		chunks := collect(t, model, proofRequest("prompt"))
		if len(chunks) != 2 || chunks[0].Delta != "result" || chunks[1].Finish != types.FinishStop ||
			chunks[1].Usage == nil || chunks[1].Usage.ModelVersion != "served" ||
			chunks[1].Usage.InputTokens != 12 || chunks[1].Usage.OutputTokens != 3 {
			t.Fatalf("unexpected unary chunks: %+v", chunks)
		}
		req := proofRequest("with tools")
		req.Tools = []types.ToolSpec{{Name: "tool"}}
		if err, ok := errors.AsType[*types.ModelError](drainErr(model, req)); !ok || err.Code != "unary_tools_unsupported" {
			t.Fatalf("expected request rejection before transport: %v", err)
		}
	})
	t.Run("model.openai-unary-refusal", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"hidden","refusal":"provider refused"},"finish_reason":"stop"}]}`)
		}))
		defer server.Close()
		chunks := collect(t, unaryModel(t, server), proofRequest("prompt"))
		if len(chunks) != 1 || chunks[0].Finish != types.FinishRefusal || chunks[0].Delta != "" {
			t.Fatalf("unexpected refusal: %+v", chunks)
		}
	})
}

func unaryModel(t *testing.T, server *httptest.Server) *openai.Provider {
	t.Helper()
	caps := wireGatewayCaps()
	caps.Streaming = false
	provider, err := openai.New(openai.Config{
		Profile:  types.ModelProfile{Name: "unary", Version: "configured", Caps: caps},
		Endpoint: server.URL, Transport: server.Client(), Keys: simpleKeys("fixture", "fixture-token"),
		UnaryOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return provider
}
