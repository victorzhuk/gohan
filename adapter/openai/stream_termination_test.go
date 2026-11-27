package openai_test

import (
	"errors"
	"strings"
	"testing"

	ssewire "github.com/victorzhuk/gohan/adapter/internal/sse"
	"github.com/victorzhuk/gohan/core/types"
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
		assertNoUsage(t, log)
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
}

// TestUsageEstimateReference pins the estimate rule against the shared
// heuristic: the streamed text and reasoning plus the original request
// must produce the same counts the sibling provider reports.
func TestUsageEstimateReference(t *testing.T) {
	raw := sse(textFrame("hello"), finishFrame("stop", ""), sseDone)
	log := drain(t, fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw}), types.ModelRequest{
		Messages: []types.Message{
			{ID: "probe", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "conformance probe"}}},
		},
	})
	u := assertSingleUsage(t, log, true)
	if u.InputTokens != 14 || u.OutputTokens != 10 {
		t.Fatalf("usage (%d, %d), want the reference (14, 10)", u.InputTokens, u.OutputTokens)
	}
	if u.KeyID != "fixture-key-1" {
		t.Errorf("KeyID %q, want fixture-key-1", u.KeyID)
	}
	if u.ModelVersion != "served-1" {
		t.Errorf("ModelVersion %q, want served-1", u.ModelVersion)
	}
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
