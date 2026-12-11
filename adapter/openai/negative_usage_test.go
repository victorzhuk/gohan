package openai_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

func TestNegativeUsage(t *testing.T) {
	t.Run("model.openai-negative-usage-estimated", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			usage string
		}{
			{"negative input", `{"prompt_tokens":-1,"completion_tokens":2}`},
			{"negative output", `{"prompt_tokens":12,"completion_tokens":-1}`},
			{"negative cached detail", `{"prompt_tokens":12,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":-1}}`},
			{"negative cache write detail", `{"prompt_tokens":12,"completion_tokens":2,"cache_write_tokens":-1}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Run("unary", func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":"result"},"finish_reason":"stop"}],"usage":%s}`, tc.usage)
					}))
					defer server.Close()
					assertEstimated(t, unaryModel(t, server))
				})
				t.Run("stream", func(t *testing.T) {
					server := usageStream(t, "", tc.usage)
					assertEstimated(t, streamingUsageModel(t, server))
				})
			})
		}
		t.Run("trailing negative preserves a valid report", func(t *testing.T) {
			server := usageStream(t, `{"prompt_tokens":12,"completion_tokens":2}`, `{"prompt_tokens":-1,"completion_tokens":3}`)
			chunks := collect(t, streamingUsageModel(t, server), proofRequest("prompt"))
			usage := chunks[len(chunks)-1].Usage
			if usage == nil || usage.Estimated || usage.InputTokens != 12 || usage.OutputTokens != 2 {
				t.Fatalf("expected valid wire usage, got %+v", usage)
			}
		})
	})
}

func usageStream(t *testing.T, first, last string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"result\"},\"finish_reason\":\"stop\"}]}\n\n")
		if first != "" {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":%s}\n\n", first)
		}
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":%s}\n\ndata: [DONE]\n\n", last)
	}))
	t.Cleanup(server.Close)
	return server
}

func streamingUsageModel(t *testing.T, server *httptest.Server) *openai.Provider {
	t.Helper()
	provider, err := openai.New(openai.Config{
		Profile:  types.ModelProfile{Name: "stream", Version: "configured", Caps: wireGatewayCaps()},
		Endpoint: server.URL, Transport: server.Client(), Keys: simpleKeys("fixture", "fixture-token"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func assertEstimated(t *testing.T, provider *openai.Provider) {
	t.Helper()
	chunks := collect(t, provider, proofRequest("prompt"))
	if len(chunks) != 2 || chunks[1].Usage == nil || !chunks[1].Usage.Estimated ||
		chunks[1].Usage.InputTokens < 0 || chunks[1].Usage.OutputTokens < 0 {
		t.Fatalf("expected estimated usage, got %+v", chunks)
	}
}
