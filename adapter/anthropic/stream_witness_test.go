package anthropic

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestStreamWitnesses(t *testing.T) {
	t.Run("adp5-33", func(t *testing.T) {
		t.Run("parameterless completed tool emits an empty object", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_p", "search"),
				compBlockStop(0),
				compMsgDelta("tool_use"),
				compStop(),
			)}
			chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
			if len(errs) != 0 {
				t.Fatalf("parameterless tool surfaced errors %v, want none", errs)
			}
			if got := executableArgs(chunks); len(got) != 1 || got[0] != "{}" {
				t.Fatalf("executable args = %v, want a single completed call with {}", got)
			}
			soleUsage(t, chunks)
		})

		for _, tc := range []struct {
			name, id, toolName string
		}{
			{"empty id", "", "search"},
			{"empty name", "toolu_e", ""},
		} {
			t.Run(tc.name+" refuses the stream", func(t *testing.T) {
				tr := &captureTransport{status: 200, body: sse(
					compMsgStart(),
					compToolStart(0, tc.id, tc.toolName),
					compArgsDelta(0, `{}`),
					compBlockStop(0),
					compMsgDelta("tool_use"),
					compStop(),
				)}
				chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
				me := soleError(t, errs)
				if me.Class != types.ClassPermanent {
					t.Fatalf("class %v, want the malformed tool block refused as permanent", me.Class)
				}
				if got := executableArgs(chunks); len(got) != 0 {
					t.Errorf("refused tool use emitted executable calls %v, want none", got)
				}
				for _, c := range chunks {
					if c.ToolUse != nil {
						t.Errorf("refused tool use emitted tool chunk %+v, want none", c.ToolUse)
					}
					if c.Finish != "" {
						t.Errorf("refused tool use emitted finish %q, want none", c.Finish)
					}
					if c.Usage != nil {
						t.Errorf("refused tool use emitted usage, want none")
					}
				}
			})
		}

		t.Run("refusal precedes any executable call", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_ok", "search"),
				compArgsDelta(0, `{"q":"ok"}`),
				compBlockStop(0),
				compToolStart(1, "toolu_bad", "search"),
				compArgsDelta(1, `{]`),
				compBlockStop(1),
				compMsgDelta("tool_use"),
				compStop(),
			)}
			chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
			me := soleError(t, errs)
			if me.Class != types.ClassPermanent {
				t.Fatalf("class %v, want the malformed batch refused as permanent", me.Class)
			}
			if got := executableArgs(chunks); len(got) != 0 {
				t.Fatalf("batch refusal emitted executable calls %v before rejecting the batch", got)
			}
			for _, c := range chunks {
				if c.Finish != "" || c.Usage != nil {
					t.Fatalf("batch refusal emitted completion chunk %+v, want no finish or usage after the refusal", c)
				}
			}
		})
	})

	t.Run("adp5-34", func(t *testing.T) {
		raw := []byte{0x00, 0xff, 0x10, 's', 'i', 'g'}
		encoded := base64.StdEncoding.EncodeToString(raw)
		tr := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"reasoning"}}`),
			event("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"`+encoded+`"}}`),
			compMsgDelta("end_turn"),
			compStop(),
		)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		if len(errs) != 0 {
			t.Fatalf("signature stream surfaced errors %v, want none", errs)
		}
		var reasoning, signature strings.Builder
		for _, c := range chunks {
			switch c.Kind {
			case types.DeltaReasoning:
				reasoning.WriteString(c.Delta)
			case types.DeltaSignature:
				signature.WriteString(c.Delta)
			}
		}
		if reasoning.String() != "reasoning" {
			t.Fatalf("reasoning text %q, want only the thinking delta", reasoning.String())
		}
		if signature.String() != string(raw) {
			t.Fatalf("signature delta %q, want the decoded opaque bytes %q", signature.String(), raw)
		}
		if strings.Contains(reasoning.String(), encoded) || strings.Contains(reasoning.String(), string(raw)) {
			t.Fatalf("reasoning channel carried signature material %q", reasoning.String())
		}
	})
}
