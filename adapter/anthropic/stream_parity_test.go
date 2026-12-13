package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type parityKeys struct{}

func (parityKeys) ProviderKey(_ context.Context, _, _ string) (types.ProviderCredential, error) {
	return types.ProviderCredential{ID: "resolved-key", Token: tenantSentinel("parity")}, nil
}

func parityRequest() types.ModelRequest {
	return types.ModelRequest{
		Messages: []types.Message{
			{ID: "probe", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "conformance probe"}}},
		},
	}
}

// drainAll keeps consuming after an error, so a terminal verdict that leaks
// completion or usage chunks stays visible.
func drainAll(m types.Model, req types.ModelRequest) ([]types.ModelChunk, []error) {
	var chunks []types.ModelChunk
	var errs []error
	for chunk, err := range m.Generate(context.Background(), req) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		chunks = append(chunks, chunk)
	}
	return chunks, errs
}

func soleUsage(t *testing.T, chunks []types.ModelChunk) *types.Usage {
	t.Helper()
	var u *types.Usage
	for _, c := range chunks {
		if c.Usage == nil {
			continue
		}
		if u != nil {
			t.Fatal("stream reported more than one usage chunk")
		}
		u = c.Usage
	}
	if u == nil {
		t.Fatal("stream reported no usage chunk")
	}
	return u
}

func executableArgs(chunks []types.ModelChunk) []string {
	var out []string
	for _, c := range chunks {
		if c.ToolUse != nil && len(c.ToolUse.Args) > 0 {
			out = append(out, string(c.ToolUse.Args))
		}
	}
	return out
}

func identityPreviews(chunks []types.ModelChunk) []types.ToolUse {
	var out []types.ToolUse
	for _, c := range chunks {
		if c.Kind == types.DeltaToolArgs && c.ToolUse != nil && len(c.ToolUse.Args) == 0 {
			out = append(out, *c.ToolUse)
		}
	}
	return out
}

func soleError(t *testing.T, errs []error) *types.ModelError {
	t.Helper()
	if len(errs) != 1 {
		t.Fatalf("stream surfaced %d errors, want exactly one", len(errs))
	}
	var me *types.ModelError
	if !errors.As(errs[0], &me) {
		t.Fatalf("error = %v (%T), want a *types.ModelError", errs[0], errs[0])
	}
	return me
}

// estimateEvents builds the no-report stream whose usage the adapter must
// estimate: one text block, a stop reason and no usage anywhere.
func estimateEvents(start string) []byte {
	return sse(
		event("message_start", start),
		event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		textDelta("hello"),
		blockStop(0),
		event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
		compStop(),
	)
}

func servedStart(model string) string {
	return `{"type":"message_start","message":{"model":"` + model + `"}}`
}

func TestUsageEstimateParity(t *testing.T) {
	t.Run("model.usage-estimate-parity", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: estimateEvents(servedStart("served-9"))}
		chunks, errs := drainAll(newTestModel(t, tr, nil), parityRequest())
		if len(errs) != 0 {
			t.Fatalf("estimate stream surfaced errors %v, want none", errs)
		}
		u := soleUsage(t, chunks)
		if u.InputTokens != 14 || u.OutputTokens != 10 {
			t.Fatalf("estimated usage (%d, %d), want the reference (14, 10)", u.InputTokens, u.OutputTokens)
		}
		if !u.Estimated {
			t.Errorf("Estimated false, want the heuristic mark")
		}
		if u.KeyID != "key-1" {
			t.Errorf("KeyID %q, want key-1", u.KeyID)
		}
		if u.ModelVersion != "served-9" {
			t.Errorf("ModelVersion %q, want the served version preserved", u.ModelVersion)
		}

		t.Run("reported input with heuristic output is marked estimated", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				event("message_start", `{"type":"message_start","message":{"model":"served-9","usage":{"input_tokens":14}}}`),
				event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
				textDelta("hello"),
				blockStop(0),
				event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
				compStop(),
			)}
			u := soleUsage(t, mustChunks(t, newTestModel(t, tr, nil), parityRequest()))
			if u.InputTokens != 14 {
				t.Errorf("InputTokens %d, want the reported 14", u.InputTokens)
			}
			if u.OutputTokens == 0 {
				t.Errorf("OutputTokens 0, want the heuristic fill")
			}
			if !u.Estimated {
				t.Errorf("Estimated false, want the mark on the heuristic output fill")
			}
		})

		t.Run("configured version without a served model", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: estimateEvents(`{"type":"message_start","message":{}}`)}
			u := soleUsage(t, mustChunks(t, newTestModel(t, tr, nil), parityRequest()))
			if u.ModelVersion != "claude-test-1" {
				t.Errorf("ModelVersion %q, want the configured profile version", u.ModelVersion)
			}
		})

		t.Run("resolved key id", func(t *testing.T) {
			mutate := func(c *Config) { c.KeySource = parityKeys{} }
			reported := &captureTransport{status: 200, body: Fixtures()["usage reported"].Body}
			if got := soleUsage(t, mustChunks(t, newTestModel(t, reported, mutate), parityRequest())).KeyID; got != "resolved-key" {
				t.Errorf("reported usage KeyID %q, want the resolved credential id", got)
			}
			estimated := &captureTransport{status: 200, body: estimateEvents(servedStart("served-9"))}
			if got := soleUsage(t, mustChunks(t, newTestModel(t, estimated, mutate), parityRequest())).KeyID; got != "resolved-key" {
				t.Errorf("estimated usage KeyID %q, want the resolved credential id", got)
			}
		})

		t.Run("provider tool counts survive fallback", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				event("message_start", servedStart("served-9")),
				event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_a","name":"web_search"}}`),
				compArgsDelta(0, `{"q":"go"}`),
				compBlockStop(0),
				event("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"server_tool_use","id":"srvtoolu_b","name":"web_search"}}`),
				compArgsDelta(1, `{"q":"llm"}`),
				compBlockStop(1),
				event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
				compStop(),
			)}
			req := parityRequest()
			req.Tools = []types.ToolSpec{{
				Name:     "web_search",
				Schema:   json.RawMessage(`{"type":"object"}`),
				Executor: types.ByProvider,
			}}
			u := soleUsage(t, mustChunks(t, newTestModel(t, tr, nil), req))
			if !u.Estimated {
				t.Errorf("Estimated false, want the heuristic mark without a provider report")
			}
			if u.ProviderToolCalls["web_search"] != 2 {
				t.Errorf("provider tool calls %v, want two web_search calls kept across the fallback", u.ProviderToolCalls)
			}
			if u.InputTokens <= 0 {
				t.Errorf("InputTokens %d, want the request estimate", u.InputTokens)
			}
		})

		t.Run("reported usage stays intact", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: Fixtures()["usage reported"].Body}
			u := soleUsage(t, mustChunks(t, newTestModel(t, tr, nil), parityRequest()))
			if u.InputTokens != 100 || u.CachedInputTokens != 20 || u.OutputTokens != 30 || u.CacheWriteTokens != 15 {
				t.Fatalf("reported usage %+v, want the provider counts intact", u)
			}
			if u.Estimated {
				t.Errorf("Estimated true for a reported usage, want the provider counts to stand")
			}
		})
	})
}

func mustChunks(t *testing.T, m types.Model, req types.ModelRequest) []types.ModelChunk {
	t.Helper()
	chunks, errs := drainAll(m, req)
	if len(errs) != 0 {
		t.Fatalf("generate: %v", errs)
	}
	return chunks
}

func TestInvalidToolArgsRefuseBatch(t *testing.T) {
	t.Run("model.invalid-tool-args-refuse-batch", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_a", "search"),
			compArgsDelta(0, `{}`),
			compBlockStop(0),
			compToolStart(1, "toolu_b", "search"),
			compArgsDelta(1, `{]`),
			compBlockStop(1),
			compMsgDelta("tool_use"),
			compStop(),
		)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassPermanent {
			t.Errorf("class %v, want the malformed batch refused as permanent", me.Class)
		}
		if got := executableArgs(chunks); len(got) != 0 {
			t.Errorf("malformed batch emitted executable calls %v, want none", got)
		}
		for _, c := range chunks {
			if c.Finish != "" {
				t.Errorf("malformed batch emitted finish %q, want none", c.Finish)
			}
			if c.Usage != nil {
				t.Errorf("malformed batch emitted usage %+v, want none", c.Usage)
			}
		}

		t.Run("valid batch keeps index order", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_a", "search"),
				compArgsDelta(0, `{}`),
				compBlockStop(0),
				compToolStart(1, "toolu_b", "search"),
				compArgsDelta(1, `{"n":1}`),
				compBlockStop(1),
				compMsgDelta("tool_use"),
				compStop(),
			)}
			chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
			if len(errs) != 0 {
				t.Fatalf("valid batch surfaced errors %v, want none", errs)
			}
			got := executableArgs(chunks)
			if len(got) != 2 || got[0] != `{}` || got[1] != `{"n":1}` {
				t.Fatalf("executable calls %v, want toolu_a with {} then toolu_b with {\"n\":1} in block-index order", got)
			}
			finishes := 0
			for _, c := range chunks {
				if c.Finish == types.FinishToolUse {
					finishes++
				}
			}
			if finishes != 1 {
				t.Errorf("finish tool_use chunks %d, want exactly one", finishes)
			}
			soleUsage(t, chunks)
		})

		t.Run("incomplete block stays non executable", func(t *testing.T) {
			fragments := []string{`{"q":`, `"go`}
			frames := []string{
				compMsgStart(),
				compToolStart(0, "toolu_1", "search"),
				compArgsDelta(0, fragments[0]),
				compArgsDelta(0, fragments[1]),
			}
			for name, body := range map[string][]byte{
				"message stop after max tokens": sse(append(slices.Clone(frames), compMsgDelta("max_tokens"), compStop())...),
				"eof without message events":    sse(frames...),
			} {
				t.Run(name, func(t *testing.T) {
					tr := &captureTransport{status: 200, body: body}
					chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
					if len(errs) != 0 {
						t.Fatalf("open block surfaced errors %v, want none", errs)
					}
					if got := executableArgs(chunks); len(got) != 0 {
						t.Errorf("open block emitted executable calls %v, want none", got)
					}
					var previews []string
					for _, chunk := range chunks {
						if chunk.Kind == types.DeltaToolArgs {
							previews = append(previews, chunk.Delta)
						}
					}
					if !slices.Equal(previews, fragments) {
						t.Errorf("previews %q, want %q", previews, fragments)
					}
					finishes := fbFinishes(chunks)
					if len(finishes) != 1 || finishes[0] != types.FinishMaxTokens {
						t.Errorf("finishes %v, want exactly one FinishMaxTokens", finishes)
					}
				})
			}
		})

		t.Run("previews stay identity only", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_p", "search"),
				compArgsDelta(0, `{"q":`),
				compArgsDelta(0, `"gohan",`),
				compArgsDelta(0, `"limit":`),
				compArgsDelta(0, `42}`),
				compBlockStop(0),
				compMsgDelta("tool_use"),
				compStop(),
			)}
			chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
			if len(errs) != 0 {
				t.Fatalf("preview stream surfaced errors %v, want none", errs)
			}
			previews := identityPreviews(chunks)
			if len(previews) != 4 {
				t.Fatalf("streamed %d previews, want one per fragment", len(previews))
			}
			for _, p := range previews {
				if p.ID != "toolu_p" || p.Name != "search" {
					t.Errorf("preview identity %s/%s, want toolu_p/search", p.ID, p.Name)
				}
			}
			got := executableArgs(chunks)
			if len(got) != 1 || got[0] != `{"q":"gohan","limit":42}` {
				t.Fatalf("executable calls %v, want exactly one with the complete arguments", got)
			}
		})

		t.Run("forced text output", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_f", forcedToolName),
				compArgsDelta(0, `{]`),
				compBlockStop(0),
				compMsgDelta("end_turn"),
				compStop(),
			)}
			req := probeReq()
			req.Options.ResponseSchema = json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`)
			chunks, errs := drainAll(newTestModel(t, tr, nil), req)
			if len(errs) != 0 {
				t.Fatalf("forced stream surfaced errors %v, want the malformed forced block as text", errs)
			}
			var text string
			for _, c := range chunks {
				if c.Kind == types.DeltaText {
					text += c.Delta
				}
			}
			if text != `{]` {
				t.Errorf("forced text %q, want the malformed arguments delivered as text", text)
			}
			if got := executableArgs(chunks); len(got) != 0 {
				t.Errorf("forced block emitted executable calls %v, want none", got)
			}
		})

		t.Run("truncated forced text output", func(t *testing.T) {
			tr := &captureTransport{status: 200, body: sse(
				compMsgStart(),
				compToolStart(0, "toolu_f", forcedToolName),
				compArgsDelta(0, `{"answer":`),
				compMsgDelta("max_tokens"),
				compStop(),
			)}
			req := probeReq()
			req.Options.ResponseSchema = json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`)
			chunks, errs := drainAll(newTestModel(t, tr, nil), req)
			if len(errs) != 0 {
				t.Fatalf("forced stream surfaced errors %v, want none", errs)
			}
			var text string
			for _, c := range chunks {
				if c.Kind == types.DeltaText {
					text += c.Delta
				}
				if c.ToolUse != nil {
					t.Errorf("forced block emitted a tool chunk %+v", c)
				}
			}
			if text != `{"answer":` {
				t.Errorf("forced text %q, want the partial arguments once", text)
			}
		})
	})
}

func TestStreamTermination(t *testing.T) {
	t.Run("premature eof after a stop reason", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(compMsgStart(), compMsgDelta("end_turn"))}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if finishes := fbFinishes(chunks); len(finishes) != 0 {
			t.Errorf("finishes %v, want none before message_stop", finishes)
		}
		for _, c := range chunks {
			if c.Usage != nil {
				t.Errorf("usage %+v reported after a premature end, want none", c.Usage)
			}
		}
	})

	t.Run("staged call is withheld on premature eof", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_e", "search"),
			compArgsDelta(0, `{}`),
			compBlockStop(0),
		)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient for a premature eof", me.Class)
		}
		if got := executableArgs(chunks); len(got) != 0 {
			t.Errorf("staged call %v emitted at eof, want it withheld", got)
		}
	})

	t.Run("repeated content block index refuses the stream", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_a", "search"),
			compArgsDelta(0, `{"q":"one"}`),
			compToolStart(0, "toolu_b", "search"),
			compBlockStop(0),
			compMsgDelta("end_turn"),
			compStop(),
		)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassPermanent {
			t.Errorf("class %v, want permanent", me.Class)
		}
		if got := me.Err.Error(); got != "provider repeated content block index 0" {
			t.Errorf("error %q, want the repeated index verdict", got)
		}
		if got := executableArgs(chunks); len(got) != 0 {
			t.Errorf("calls %v emitted for a refused stream, want none", got)
		}
	})

	t.Run("message stop without a stop reason", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(compMsgStart(), compStop())}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if finishes := fbFinishes(chunks); len(finishes) != 0 {
			t.Errorf("finishes %v, want none without a stop reason", finishes)
		}
	})

	t.Run("unknown stop reason", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(compMsgStart(), compMsgDelta("pause_turn"), compStop())}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if finishes := fbFinishes(chunks); len(finishes) != 0 {
			t.Errorf("finishes %v, want none for an unknown stop reason", finishes)
		}
		for _, c := range chunks {
			if c.Usage != nil {
				t.Errorf("usage %+v reported for an unknown stop reason, want none", c.Usage)
			}
		}
	})

	t.Run("open block at eof keeps truncation", func(t *testing.T) {
		tr := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_e", "search"),
			compArgsDelta(0, `{"q":"par`),
		)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		if len(errs) != 0 {
			t.Fatalf("open block at eof surfaced errors %v, want none", errs)
		}
		finishes := fbFinishes(chunks)
		if len(finishes) != 1 || finishes[0] != types.FinishMaxTokens {
			t.Fatalf("finishes %v, want exactly one FinishMaxTokens", finishes)
		}
		if got := executableArgs(chunks); len(got) != 0 {
			t.Errorf("executable calls %v, want the open block kept a preview", got)
		}
	})

	t.Run("crlf and multiline data decode", func(t *testing.T) {
		raw := "event: message_delta\r\ndata: {\"type\":\"message_delta\",\"delta\":\r\ndata:  {\"stop_reason\":\"end_turn\"}}\r\n\r\n" + compStop()
		tr := &captureTransport{status: 200, body: []byte(raw)}
		chunks, errs := drainAll(newTestModel(t, tr, nil), probeReq())
		if len(errs) != 0 {
			t.Fatalf("crlf stream surfaced errors %v, want none", errs)
		}
		finishes := fbFinishes(chunks)
		if len(finishes) != 1 || finishes[0] != types.FinishStop {
			t.Fatalf("finishes %v, want exactly one FinishStop from the multiline frame", finishes)
		}
	})

	t.Run("model.tool-args-stream-cap", func(t *testing.T) {
		valid := "{\"a\":\"" + strings.Repeat("a", types.MaxToolArgsBytes-8) + "\"}"
		capped := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_c", "search"),
			compArgsDelta(0, valid),
			compArgsDelta(0, "b"),
			compBlockStop(0),
			compMsgDelta("tool_use"),
			compStop(),
		)}
		chunks, errs := drainAll(newTestModel(t, capped, nil), probeReq())
		me := soleError(t, errs)
		if me.Class != types.ClassPermanent {
			t.Errorf("class %v, want permanent", me.Class)
		}
		if !strings.Contains(me.Error(), "content block 0 streamed tool arguments above the byte cap") {
			t.Errorf("error %q does not name the capped block", me.Error())
		}
		if got := executableArgs(chunks); len(got) != 0 {
			t.Errorf("executable calls %v, want none", got)
		}
		for _, c := range chunks {
			if c.Finish != "" {
				t.Errorf("finish %q emitted past the cap, want none", c.Finish)
			}
			if c.Usage != nil {
				t.Errorf("usage %+v emitted past the cap, want none", c.Usage)
			}
		}

		atCap := &captureTransport{status: 200, body: sse(
			compMsgStart(),
			compToolStart(0, "toolu_c", "search"),
			compArgsDelta(0, valid),
			compBlockStop(0),
			compMsgDelta("tool_use"),
			compStop(),
		)}
		chunks, errs = drainAll(newTestModel(t, atCap, nil), probeReq())
		if len(errs) != 0 {
			t.Fatalf("stream at the cap surfaced errors %v, want none", errs)
		}
		if got := executableArgs(chunks); len(got) != 1 || got[0] != valid {
			t.Fatalf("executable calls %v, want one call holding the full argument set", got)
		}
	})

	t.Run("estimate-retains-no-streamed-text", func(t *testing.T) {
		events := make([]string, 0, 132)
		events = append(events, compMsgStart())
		events = append(events, event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
		for range 128 {
			events = append(events, textDelta(strings.Repeat("a", 1<<20)))
		}
		events = append(events, event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`), compStop())
		tr := &captureTransport{status: 200, body: sse(events...)}
		base := heapAlloc()
		var output, grown int64
		usageChunks := 0
		for c, err := range newTestModel(t, tr, nil).Generate(context.Background(), parityRequest()) {
			if err != nil {
				t.Fatalf("estimate stream surfaced error %v, want none", err)
			}
			if c.Usage == nil {
				continue
			}
			usageChunks++
			output = int64(c.Usage.OutputTokens)
			runtime.GC()
			grown = heapAlloc() - base
		}
		if usageChunks != 1 {
			t.Fatalf("stream reported %d usage chunks, want one", usageChunks)
		}
		if want := int64(8 + (128<<20)/4); output != want {
			t.Fatalf("OutputTokens %d, want %d", output, want)
		}
		if grown >= 64<<20 {
			t.Fatalf("heap grew %d bytes across a 128 MiB stream, want the streamed text retained by no path", grown)
		}
	})
}

// heapAlloc reads the live heap; the retention subtests compare its growth
// against the bytes the stream carried.
func heapAlloc() int64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapAlloc)
}

func TestRetryAfterDate(t *testing.T) {
	date := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	tr := &captureTransport{status: 429, header: http.Header{"Retry-After": {date}}}
	tr.body = []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`)
	m := newTestModel(t, tr, nil)
	_, err := collectChunks(context.Background(), m, probeReq())
	var me *types.ModelError
	if !errors.As(err, &me) {
		t.Fatalf("err = %v (%T), want a *types.ModelError", err, err)
	}
	if me.Class != types.ClassRateLimited {
		t.Errorf("class %v, want rate limited", me.Class)
	}
	if me.RetryAfter <= 55*time.Minute || me.RetryAfter > time.Hour {
		t.Errorf("RetryAfter %s, want the parsed future date between 55m and 1h", me.RetryAfter)
	}
}
