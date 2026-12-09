package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"

	ssewire "github.com/victorzhuk/gohan/adapter/internal/sse"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/tokens"
)

// TestStreamTermination pins the deferred commit: a recognized finish
// reason stages, and the pending calls, the finish and the usage commit
// only at [DONE] or clean EOF.
func TestStreamTermination(t *testing.T) {
	executable := func(log *yieldLog) []types.ToolUse {
		var out []types.ToolUse
		for _, c := range log.chunks {
			if c.Kind == types.DeltaToolArgs {
				continue
			}
			if c.ToolUse != nil && len(c.ToolUse.Args) > 0 {
				out = append(out, *c.ToolUse)
			}
		}
		return out
	}
	assertNoUsage := func(t *testing.T, log *yieldLog) {
		t.Helper()
		if reports := log.usageReports(); len(reports) != 0 {
			t.Fatalf("streamed %d usage reports, want none", len(reports))
		}
	}
	assertSingleErr := func(t *testing.T, log *yieldLog) *types.ModelError {
		t.Helper()
		if len(log.errs) != 1 {
			t.Fatalf("streamed %d errors (%v), want exactly one", len(log.errs), log.errs)
		}
		me := log.firstModelErr()
		if me == nil {
			t.Fatalf("error %v is not a model error", log.errs[0])
		}
		return me
	}

	t.Run("trailing usage commits at done", func(t *testing.T) {
		raw := sse(toolFrame(0, "call-1", "echo", argsValid), finishFrame("tool_calls", ""), usageFrame(usageTotals), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("trailing usage at done"))
		calls := executable(log)
		if len(calls) != 1 || calls[0].ID != "call-1" {
			t.Fatalf("completed calls %v, want one executable call-1", calls)
		}
		if got := log.finalFinish(); got != types.FinishToolUse {
			t.Errorf("final finish %q, want %q", got, types.FinishToolUse)
		}
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Errorf("usage (%d, %d), want (40, 10)", u.InputTokens, u.OutputTokens)
		}
	})

	t.Run("trailing usage commits at clean eof", func(t *testing.T) {
		raw := sse(toolFrame(0, "call-1", "echo", argsValid), finishFrame("tool_calls", ""), usageFrame(usageTotals))
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("trailing usage at eof"))
		calls := executable(log)
		if len(calls) != 1 || calls[0].ID != "call-1" {
			t.Fatalf("completed calls %v, want one executable call-1", calls)
		}
		if got := log.finalFinish(); got != types.FinishToolUse {
			t.Errorf("final finish %q, want %q", got, types.FinishToolUse)
		}
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Errorf("usage (%d, %d), want (40, 10)", u.InputTokens, u.OutputTokens)
		}
	})

	t.Run("malformed frame before done refuses the batch", func(t *testing.T) {
		raw := sse(toolFrame(0, "call-1", "echo", argsValid), finishFrame("tool_calls", usageTotals), "data: {broken}\n\n", sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("broken frame"))
		me := assertSingleErr(t, log)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if calls := executable(log); len(calls) != 0 {
			t.Errorf("completed calls %v, want none: a broken frame must refuse the batch", calls)
		}
		if got := log.finalFinish(); got != "" {
			t.Errorf("final finish %q, want none", got)
		}
		// The broken frame refuses the batch, but the usage the finish
		// frame already reported survives the failure chunk.
		if u := log.usageReports(); len(u) != 1 || u[0].InputTokens != 40 || u[0].OutputTokens != 10 {
			t.Errorf("streamed %d usage reports, want the finish frame's totals (40,10) preserved on the failure chunk", len(u))
		}
	})

	t.Run("unknown reason fails before commit", func(t *testing.T) {
		raw := sse(toolFrame(0, "call-1", "echo", argsValid), finishFrame("rebalanced", ""), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("unknown reason"))
		me := assertSingleErr(t, log)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if calls := executable(log); len(calls) != 0 {
			t.Errorf("completed calls %v, want none: an unknown reason must fail before any pending call emits", calls)
		}
		if got := log.finalFinish(); got != "" {
			t.Errorf("final finish %q, want none", got)
		}
		assertNoUsage(t, log)
	})

	t.Run("reasonless done invents no reason", func(t *testing.T) {
		raw := sse(textFrame("ok"), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("reasonless done"))
		if got := log.finalFinish(); got != "" {
			t.Errorf("final finish %q, want an empty finish from a reasonless [DONE]", got)
		}
		assertSingleUsage(t, log, true)
	})

	t.Run("eof without terminal evidence fails", func(t *testing.T) {
		raw := textFrame("ok")
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("bare eof"))
		me := assertSingleErr(t, log)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if got := log.finalFinish(); got != "" {
			t.Errorf("final finish %q, want none", got)
		}
		assertNoUsage(t, log)
	})

	t.Run("eof with pending calls truncates", func(t *testing.T) {
		raw := toolFrame(0, "call-1", "echo", argsValid)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("pending at eof"))
		if log.firstModelErr() != nil {
			t.Fatalf("pending calls at eof errored: %v; want the truncation terminal", log.firstModelErr())
		}
		if got := log.finalFinish(); got != types.FinishMaxTokens {
			t.Errorf("final finish %q, want %q", got, types.FinishMaxTokens)
		}
		if calls := executable(log); len(calls) != 0 {
			t.Errorf("completed calls %v, want none", calls)
		}
	})

	t.Run("oversized frame fails", func(t *testing.T) {
		big := strings.Repeat("a", 8<<20+1)
		raw := sse("data: "+big+"\n\n", sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("oversized frame"))
		me := assertSingleErr(t, log)
		if me.Class != types.ClassTransient {
			t.Errorf("class %v, want transient", me.Class)
		}
		if !errors.Is(me, ssewire.ErrFrameTooLarge) {
			t.Errorf("error %v does not match sse.ErrFrameTooLarge", me)
		}
		assertNoUsage(t, log)
	})

	t.Run("crlf and multiline data decode", func(t *testing.T) {
		raw := sse(
			"data: {\"model\":\"served-1\",\"choices\":[\r\ndata: {\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\r\n\r\n",
			finishFrame("stop", ""),
			sseDone,
		)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("crlf multiline"))
		var texts []string
		for _, c := range log.chunks {
			// The terminal chunk carries the zero Kind; only a real
			// content delta has text.
			if c.Kind == types.DeltaText && c.Delta != "" {
				texts = append(texts, c.Delta)
			}
		}
		if len(texts) != 1 || texts[0] != "hi" {
			t.Errorf("streamed text %q, want one chunk \"hi\" joined across the data lines", texts)
		}
		if got := log.finalFinish(); got != types.FinishStop {
			t.Errorf("final finish %q, want %q", got, types.FinishStop)
		}
	})

	t.Run("model.tool-args-stream-cap", func(t *testing.T) {
		valid := "{\"a\":\"" + strings.Repeat("a", types.MaxToolArgsBytes-8) + "\"}"
		// toolFrame carries wire-encoded arguments, like argsValid: the
		// quotes of the argument JSON need the backslash escapes on the
		// frame so the decoded fragment measures len(valid).
		wire := strings.ReplaceAll(valid, `"`, `\"`)
		raw := sse(toolFrame(0, "call-1", "echo", wire), finishFrame("tool_calls", ""), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), compositionRequest("args at the cap"))
		calls := executable(log)
		if len(calls) != 1 || calls[0].ID != "call-1" {
			t.Fatalf("completed calls %v, want one executable call-1", calls)
		}
		if string(calls[0].Args) != valid {
			t.Fatalf("call args %d bytes, want the full %d-byte argument set", len(calls[0].Args), len(valid))
		}
		if got := log.finalFinish(); got != types.FinishToolUse {
			t.Errorf("final finish %q, want %q", got, types.FinishToolUse)
		}
		assertSingleUsage(t, log, true)

		over := sse(toolFrame(0, "call-1", "echo", wire), toolFrame(0, "", "", "b"), finishFrame("tool_calls", ""), sseDone)
		log = drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: over}), compositionRequest("args past the cap"))
		me := assertSingleErr(t, log)
		if me.Class != types.ClassPermanent {
			t.Errorf("class %v, want permanent", me.Class)
		}
		if !strings.Contains(me.Error(), `tool call "call-1" carries arguments above the byte cap`) {
			t.Errorf("error %q does not name the capped call", me.Error())
		}
		if calls := executable(log); len(calls) != 0 {
			t.Errorf("completed calls %v, want none", calls)
		}
		if got := log.finalFinish(); got != "" {
			t.Errorf("final finish %q, want none", got)
		}
		assertNoUsage(t, log)

		req := compositionRequest("args past the cap, forced")
		req.Options.ResponseSchema = json.RawMessage(`{"type":"object"}`)
		log = drain(t, fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Constrained = true }), &sseTransport{status: 200, raw: over}), req)
		me = assertSingleErr(t, log)
		if me.Class != types.ClassPermanent {
			t.Errorf("forced class %v, want permanent", me.Class)
		}
		if !strings.Contains(me.Error(), `tool call "call-1" carries arguments above the byte cap`) {
			t.Errorf("forced error %q does not name the capped call", me.Error())
		}
		if calls := executable(log); len(calls) != 0 {
			t.Errorf("forced completed calls %v, want none", calls)
		}
		assertNoUsage(t, log)
	})

	t.Run("estimate-retains-no-streamed-text", func(t *testing.T) {
		base := heapAlloc()
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, reader: &lazyFrames{frames: 128}})
		var output, grown int64
		finishes := 0
		for c, e := range p.Generate(context.Background(), compositionRequest("estimate retains no text")) {
			if e != nil {
				t.Fatalf("stream surfaced error %v, want none", e)
			}
			if c.Finish == "" {
				continue
			}
			finishes++
			if c.Usage == nil {
				t.Fatal("finish chunk carries no usage")
			}
			output = int64(c.Usage.OutputTokens)
			runtime.GC()
			grown = heapAlloc() - base
		}
		if finishes != 1 {
			t.Fatalf("stream reported %d finish chunks, want one", finishes)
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

// lazyFrames streams one-MiB text frames one at a time, so the fixture
// never holds the whole body the adapter streams through.
type lazyFrames struct {
	frames  int
	emitted int
	buf     []byte
	done    bool
}

func (l *lazyFrames) Read(p []byte) (int, error) {
	for len(l.buf) == 0 {
		if l.emitted >= l.frames {
			if l.done {
				return 0, io.EOF
			}
			l.buf = append(l.buf, finishFrame("stop", "")...)
			l.buf = append(l.buf, sseDone...)
			l.done = true
			continue
		}
		l.buf = append(l.buf[:0], textFrame(strings.Repeat("a", 1<<20))...)
		l.emitted++
	}
	n := copy(p, l.buf)
	l.buf = l.buf[n:]
	return n, nil
}

// TestUsageEstimateReference pins the estimate rule against the shared
// heuristic: the streamed text and reasoning plus the original request
// must produce the same counts the sibling provider reports.
func TestUsageEstimateReference(t *testing.T) {
	t.Run("fragmented-stream-matches-heuristic", func(t *testing.T) {
		reference := types.ModelRequest{
			Messages: []types.Message{
				{ID: "probe", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "conformance probe"}}},
			},
		}
		raw := sse(textFrame("hel"), textFrame("lo"), finishFrame("stop", ""), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), reference)
		u := assertSingleUsage(t, log, true)
		if u.InputTokens != 14 || u.OutputTokens != 10 {
			t.Fatalf("usage (%d, %d), want the reference (14, 10)", u.InputTokens, u.OutputTokens)
		}
		joined := types.ModelRequest{
			Messages: []types.Message{{Blocks: []types.Block{types.Text{Text: "hello"}}}},
		}
		if want := tokens.Heuristic.Estimate(joined, proofCaps(nil)); u.OutputTokens != want {
			t.Fatalf("estimated output %d, want the heuristic over the joined text (%d)", u.OutputTokens, want)
		}
		if u.KeyID != "fixture-key-1" {
			t.Errorf("KeyID %q, want fixture-key-1", u.KeyID)
		}
		if u.ModelVersion != "served-1" {
			t.Errorf("ModelVersion %q, want served-1", u.ModelVersion)
		}
	})
}

// servedTextFrame streams one content delta naming the model that served it.
func servedTextFrame(model, text string) string {
	return `data: {"model":"` + model + `","choices":[{"index":0,"delta":{"content":"` + text + `"}}]}` + "\n\n"
}

// plainTextFrame streams one content delta without a model field.
func plainTextFrame(text string) string {
	return `data: {"choices":[{"index":0,"delta":{"content":"` + text + `"}}]}` + "\n\n"
}

// servedFinishFrame stages a finish reason naming the served model, with an
// optional trailing usage object.
func servedFinishFrame(model, reason, usageJSON string) string {
	out := `data: {"model":"` + model + `","choices":[{"index":0,"delta":{},"finish_reason":"` + reason + `"}]`
	if usageJSON != "" {
		out += `,"usage":` + usageJSON
	}
	return out + "}\n\n"
}

// plainFinishFrame stages a finish reason without a model field.
func plainFinishFrame(reason, usageJSON string) string {
	out := `data: {"choices":[{"index":0,"delta":{},"finish_reason":"` + reason + `"}]`
	if usageJSON != "" {
		out += `,"usage":` + usageJSON
	}
	return out + "}\n\n"
}

// TestUsageModelVersion pins the served-or-configured resolution at the
// commit: every usage chunk names the model the stream served and falls
// back to the configured version only when no frame carried a model.
func TestUsageModelVersion(t *testing.T) {
	reference := types.ModelRequest{
		Messages: []types.Message{
			{ID: "probe", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "conformance probe"}}},
		},
	}

	t.Run("estimate carries the served model", func(t *testing.T) {
		raw := sse(servedTextFrame("served-9", "hello"), servedFinishFrame("served-9", "stop", ""), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), reference)
		u := assertSingleUsage(t, log, true)
		if u.InputTokens != 14 || u.OutputTokens != 10 {
			t.Fatalf("usage (%d, %d), want the reference (14, 10)", u.InputTokens, u.OutputTokens)
		}
		if u.ModelVersion != "served-9" {
			t.Errorf("ModelVersion %q, want the served model served-9, not the configured %q", u.ModelVersion, fixtureVersion)
		}
	})

	t.Run("reported usage carries the served model", func(t *testing.T) {
		raw := sse(servedTextFrame("served-9", "hello"), servedFinishFrame("served-9", "stop", usageTotals), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), reference)
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Fatalf("usage (%d, %d), want the reported (40, 10)", u.InputTokens, u.OutputTokens)
		}
		if u.ModelVersion != "served-9" {
			t.Errorf("ModelVersion %q, want the served model served-9", u.ModelVersion)
		}
	})

	t.Run("estimate without a served model uses the configured version", func(t *testing.T) {
		raw := sse(plainTextFrame("hello"), plainFinishFrame("stop", ""), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), reference)
		u := assertSingleUsage(t, log, true)
		if u.InputTokens != 14 || u.OutputTokens != 10 {
			t.Fatalf("usage (%d, %d), want the reference (14, 10)", u.InputTokens, u.OutputTokens)
		}
		if u.ModelVersion != fixtureVersion {
			t.Errorf("ModelVersion %q, want the configured version %q", u.ModelVersion, fixtureVersion)
		}
	})

	t.Run("reported usage without a served model uses the configured version", func(t *testing.T) {
		raw := sse(plainTextFrame("hello"), plainFinishFrame("stop", usageTotals), sseDone)
		log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), reference)
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Fatalf("usage (%d, %d), want the reported (40, 10)", u.InputTokens, u.OutputTokens)
		}
		if u.ModelVersion != fixtureVersion {
			t.Errorf("ModelVersion %q, want the configured version %q", u.ModelVersion, fixtureVersion)
		}
	})
}
