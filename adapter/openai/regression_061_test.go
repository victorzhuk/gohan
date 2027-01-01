package openai_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestStreamStrictnessWitnesses(t *testing.T) {
	t.Run("model.openai-in-stream-error", func(t *testing.T) {
		frame := `data: {"choices":[` +
			`{"index":0,"delta":{"content":"a"}},` +
			`{"index":0,"delta":{"content":"b"}}]}` + "\n\n"
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: frame})
		log := drain(t, p, compositionRequest("multi-choice frame"))
		if len(log.errs) != 1 {
			t.Fatalf("%d errors, want one refusal for extra choices", len(log.errs))
		}
		me, ok := errors.AsType[*types.ModelError](log.errs[0])
		if !ok || me.Class != types.ClassPermanent {
			t.Errorf("error %v, want a permanent model error", log.errs[0])
		}
	})

	t.Run("model.tool-args-stream-cap", func(t *testing.T) {
		args := strings.Repeat("a", 600<<10)
		raw := sse(
			toolFrame(0, "call-1", "tool_one", args),
			toolFrame(1, "call-2", "tool_two", args),
			finishFrame("tool_calls", ""),
			sseDone,
		)
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
		log := drain(t, p, compositionRequest("aggregate staged cap"))
		if len(log.errs) != 1 {
			t.Fatalf("%d errors, want one refusal for the aggregate staged cap", len(log.errs))
		}
		me, ok := errors.AsType[*types.ModelError](log.errs[0])
		if !ok || me.Class != types.ClassPermanent || !strings.Contains(me.Error(), "aggregate") {
			t.Errorf("error %v, want a permanent aggregate cap refusal", log.errs[0])
		}
	})
}

func TestTranscribeStrictnessWitnesses(t *testing.T) {
	t.Run("model.transcribe-error-classes", func(t *testing.T) {
		cases := []struct {
			name    string
			payload any
		}{
			{"missing text", map[string]any{"usage": map[string]any{"type": "duration", "seconds": 12}}},
			{"negative duration", map[string]any{"text": "ok", "usage": map[string]any{"type": "duration", "seconds": -1}}},
			{"oversized response", strings.Repeat("x", (1<<20)+16)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, server := serveTranscribe(t, func(_ int, _ []byte) (int, http.Header, any) {
					return http.StatusOK, nil, tc.payload
				})
				e := buildTranscriber(t, transcribeProfile(), simpleKeys(transcribeKeyID, tenantToken("transcribe")), server.Client(), server.URL, nil)
				_, err := e.Transcribe(t.Context(), types.TranscribeRequest{
					Audio: types.Audio{MIME: "audio/wav", Data: []byte("wav-bytes")},
				})
				me := transcribeClassErr(t, err)
				if me.Class != types.ClassPermanent {
					t.Errorf("class %d, want permanent refusal", me.Class)
				}
			})
		}
	})
}
