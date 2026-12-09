package openai_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

// frameErrorChunk builds one SSE data frame carrying an in-stream error
// object with a string code; an empty code omits the field.
func frameErrorChunk(code, typ, message string) string {
	fields := `"message":` + strconv.Quote(message) + `,"type":` + strconv.Quote(typ)
	if code != "" {
		fields += `,"code":` + strconv.Quote(code)
	}
	return "data: {\"error\":{" + fields + "}}\n\n"
}

// frameNumericErrorChunk builds the same frame with a JSON number code.
func frameNumericErrorChunk(code int, typ, message string) string {
	fields := `"message":` + strconv.Quote(message) + `,"type":` + strconv.Quote(typ) + `,"code":` + strconv.Itoa(code)
	return "data: {\"error\":{" + fields + "}}\n\n"
}

// frameRefusalChunk builds one SSE data frame carrying a refusal delta.
func frameRefusalChunk(text string) string {
	return `data: {"model":"served-1","choices":[{"index":0,"delta":{"refusal":` + strconv.Quote(text) + `}}]}` + "\n\n"
}

// assertFrameTerminalError pins the contract every in-stream error case
// shares: exactly one ModelError of the wanted class carrying the provider
// message, and no success, finish or usage output after it.
func assertFrameTerminalError(t *testing.T, log *yieldLog, wantClass types.ErrorClass, wantMessage string) {
	t.Helper()
	if n := len(log.errs); n != 1 {
		t.Errorf("stream yielded %d errors, want exactly one; an in-stream error frame fails the stream once", n)
	}
	merr := log.firstModelErr()
	if merr == nil {
		t.Fatalf("in-stream error frame produced no ModelError; the stream must fail on the frame")
	}
	if merr.Class != wantClass {
		t.Errorf("in-stream error class %d, want %d; the frame classifier must keep the table class", merr.Class, wantClass)
	}
	if merr.Provider != fixtureProfile {
		t.Errorf("error provider %q, want %q", merr.Provider, fixtureProfile)
	}
	if got := merr.Err.Error(); got != wantMessage {
		t.Errorf("error message %q, want %q; the provider message must survive", got, wantMessage)
	}
	if after := log.chunksAfterError(); after != 0 {
		t.Errorf("%d chunks yielded after the in-stream error; no success, finish or usage chunk may follow", after)
	}
	if fin := log.finalFinish(); fin != "" {
		t.Errorf("failed stream finalized with finish %q, want none", fin)
	}
	if u := len(log.usageReports()); u != 0 {
		t.Errorf("failed stream yielded %d usage reports, want none", u)
	}
}

func TestStreamFrames(t *testing.T) {
	t.Run("model.openai-stream-usage-reported", func(t *testing.T) {
		raw := sse(textFrame("ok"), finishFrame("stop", ""), usageFrame(usageTotals), sseDone)
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
		log := drain(t, p, compositionRequest("reported usage"))
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Errorf("reported totals (%d,%d), want the wire totals (40,10); the estimator must not be consulted when the wire reports", u.InputTokens, u.OutputTokens)
		}
		if u.ModelVersion != fixtureVersion {
			t.Errorf("model version %q, want the served version %q", u.ModelVersion, fixtureVersion)
		}
		if u.KeyID != fixtureKeyID {
			t.Errorf("key id %q, want %q", u.KeyID, fixtureKeyID)
		}
	})

	t.Run("model.openai-stream-usage-zero", func(t *testing.T) {
		t.Run("full_details_reported", func(t *testing.T) {
			const detailFull = `{"prompt_tokens":40,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":4},"cache_write_tokens":3}`
			raw := sse(textFrame("ok"), finishFrame("stop", detailFull), sseDone)
			p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("full usage details"))
			u := assertSingleUsage(t, log, false)
			if u.InputTokens != 33 || u.OutputTokens != 10 {
				t.Errorf("disjoint totals (in %d, out %d), want (33,10); the input total excludes the cached detail inside the prompt total", u.InputTokens, u.OutputTokens)
			}
			if u.CachedInputTokens != 4 || u.CacheWriteTokens != 3 {
				t.Errorf("cache details (read %d, write %d), want the reported (4,3)", u.CachedInputTokens, u.CacheWriteTokens)
			}
		})
		t.Run("totals_only_reported", func(t *testing.T) {
			raw := sse(textFrame("ok"), finishFrame("stop", usageSmall), sseDone)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("totals-only usage"))
			u := assertSingleUsage(t, log, false)
			if u.InputTokens != 11 || u.OutputTokens != 7 {
				t.Errorf("reported totals (%d,%d), want the wire totals (11,7)", u.InputTokens, u.OutputTokens)
			}
			if u.CachedInputTokens != 0 || u.CacheWriteTokens != 0 {
				t.Errorf("absent cache details (read %d, write %d), want zeros; absent detail fields are never estimated", u.CachedInputTokens, u.CacheWriteTokens)
			}
		})
		t.Run("nonzero_input_zero_output_reported", func(t *testing.T) {
			const promptOnly = `{"prompt_tokens":40,"completion_tokens":0}`
			raw := sse(textFrame("hello"), finishFrame("stop", promptOnly), sseDone)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("prompt-only usage"))
			u := assertSingleUsage(t, log, false)
			if u.InputTokens != 40 {
				t.Errorf("InputTokens %d, want the reported 40 preserved", u.InputTokens)
			}
			if u.OutputTokens != 0 {
				t.Errorf("OutputTokens %d, want the reported 0; a zero output total is authoritative", u.OutputTokens)
			}
		})
		t.Run("all_zero_block_counts_absent", func(t *testing.T) {
			const usageZero = `{"prompt_tokens":0,"completion_tokens":0}`
			raw := sse(textFrame("ok"), finishFrame("stop", usageZero), sseDone)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("all-zero usage"))
			u := assertSingleUsage(t, log, true)
			if u.InputTokens <= 0 || u.OutputTokens <= 0 {
				t.Errorf("estimated totals (%d,%d), want both positive; an all-zero block must read as absent", u.InputTokens, u.OutputTokens)
			}
		})
		t.Run("trailing_zero_block_after_report", func(t *testing.T) {
			const usageZero = `{"prompt_tokens":0,"completion_tokens":0}`
			raw := sse(textFrame("ok"), finishFrame("stop", usageTotals), usageFrame(usageZero), sseDone)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("zero block after a report"))
			u := assertSingleUsage(t, log, false)
			if u.InputTokens != 40 || u.OutputTokens != 10 {
				t.Errorf("reported totals (%d,%d), want the earlier wire totals (40,10); a trailing all-zero block must not replace a nonzero report", u.InputTokens, u.OutputTokens)
			}
		})
	})

	t.Run("model.openai-in-stream-error", func(t *testing.T) {
		raw := sse(
			frameErrorChunk("insufficient_quota", "insufficient_quota", "You exceeded your current quota."),
			textFrame("never"),
			finishFrame("stop", usageTotals),
			sseDone,
		)
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
		log := drain(t, p, compositionRequest("in-stream quota error"))
		assertFrameTerminalError(t, log, types.ClassRateLimited, "provider error: You exceeded your current quota.")
		t.Run("numeric_code", func(t *testing.T) {
			raw := sse(
				frameNumericErrorChunk(429, "rate_limit_error", "Numeric quota code."),
				textFrame("never"),
				sseDone,
			)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("numeric error code"))
			assertFrameTerminalError(t, log, types.ClassTransient, "provider error: Numeric quota code.")
		})
	})

	t.Run("model.openai-in-stream-error-classes", func(t *testing.T) {
		cases := []struct {
			name      string
			code      string
			typ       string
			wantClass types.ErrorClass
		}{
			{"context_length_code", "context_length_exceeded", "invalid_request_error", types.ClassContextOverflow},
			{"retired_model_code", "model_retired", "invalid_request_error", types.ClassDeprecated},
			{"quota_type_without_code", "", "rate_limit_exceeded", types.ClassRateLimited},
			{"unrecognized_code_and_type", "future_unknown_code", "server_error", types.ClassTransient},
			{"unrecognized_code_recognized_type", "future_unknown_code", "rate_limit_exceeded", types.ClassTransient},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw := sse(
					frameErrorChunk(tc.code, tc.typ, "The model refused."),
					textFrame("never"),
					finishFrame("stop", usageTotals),
					sseDone,
				)
				p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
				log := drain(t, p, compositionRequest("in-stream class "+tc.name))
				assertFrameTerminalError(t, log, tc.wantClass, "provider error: The model refused.")
			})
		}
	})

	t.Run("model.openai-refusal-finish", func(t *testing.T) {
		raw := sse(
			toolFrame(0, "call-1", "echo", argsOpen),
			frameRefusalChunk("I cannot help with that request."),
			finishFrame("stop", usageTotals),
			sseDone,
		)
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
		log := drain(t, p, compositionRequest("refusal finish"))
		if fin := log.finalFinish(); fin != types.FinishRefusal {
			t.Errorf("terminal finish %q, want FinishRefusal; the staged refusal must not be overridden by the later stop reason", fin)
		}
		for _, c := range log.chunks {
			if c.Kind == types.DeltaText && c.Delta != "" {
				t.Errorf("refusal surfaced a text delta %q; a refusal stages the finish without emitting text", c.Delta)
			}
			if c.ToolUse != nil && c.Kind != types.DeltaToolArgs {
				t.Errorf("refused stream completed call %s(%s); pending arguments must never execute after a refusal", c.ToolUse.ID, string(c.ToolUse.Args))
			}
		}
		u := assertSingleUsage(t, log, false)
		if u.InputTokens != 40 || u.OutputTokens != 10 {
			t.Errorf("trailing usage (%d,%d), want the wire totals (40,10) retained exactly once", u.InputTokens, u.OutputTokens)
		}
		t.Run("refusal_eof_without_done", func(t *testing.T) {
			raw := sse(frameRefusalChunk("I cannot help with that request."))
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest("refusal at clean EOF"))
			if fin := log.finalFinish(); fin != types.FinishRefusal {
				t.Errorf("EOF finish %q, want FinishRefusal; a staged refusal must end a clean EOF", fin)
			}
			assertSingleUsage(t, log, true)
		})
		refusalSurvivesReason := func(t *testing.T, reason, note string) {
			t.Helper()
			raw := sse(
				toolFrame(0, "call-1", "echo", argsOpen),
				frameRefusalChunk("I cannot help with that request."),
				finishFrame(reason, usageTotals),
				sseDone,
			)
			p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
			log := drain(t, p, compositionRequest(note))
			if fin := log.finalFinish(); fin != types.FinishRefusal {
				t.Errorf("terminal finish %q, want FinishRefusal; the reason %q must not override a staged refusal", fin, reason)
			}
			if n := len(log.errs); n != 0 {
				t.Errorf("stream yielded %d errors (%v), want none; the staged refusal must commit", n, log.errs)
			}
			for _, c := range log.chunks {
				if c.Kind == types.DeltaText && c.Delta != "" {
					t.Errorf("refusal surfaced a text delta %q; a refusal stages the finish without emitting text", c.Delta)
				}
				if c.ToolUse != nil && c.Kind != types.DeltaToolArgs {
					t.Errorf("refused stream completed call %s(%s); pending arguments must never execute after a refusal", c.ToolUse.ID, string(c.ToolUse.Args))
				}
			}
			u := assertSingleUsage(t, log, false)
			if u.InputTokens != 40 || u.OutputTokens != 10 {
				t.Errorf("trailing usage (%d,%d), want the wire totals (40,10) retained", u.InputTokens, u.OutputTokens)
			}
		}
		t.Run("refusal_then_error_reason", func(t *testing.T) {
			refusalSurvivesReason(t, "error", "refusal then error reason")
		})
		t.Run("refusal_then_unknown_reason", func(t *testing.T) {
			refusalSurvivesReason(t, "quantum_flap", "refusal then unknown reason")
		})
	})
	t.Run("model.openai-error-after-usage-keeps-the-report", func(t *testing.T) {
		raw := sse(
			textFrame("ok"),
			usageFrame(usageTotals),
			frameErrorChunk("server_error", "server_error", "The stream broke."),
			sseDone,
		)
		p := fixtureProvider(t, proofCaps(nil), &sseTransport{status: 200, raw: raw})
		log := drain(t, p, compositionRequest("usage then failure"))
		merr := log.firstModelErr()
		if merr == nil {
			t.Fatalf("no ModelError after a valid usage frame")
		}
		if merr.Class != types.ClassTransient {
			t.Errorf("error class %d, want %d", merr.Class, types.ClassTransient)
		}
		if got := merr.Err.Error(); got != "provider error: The stream broke." {
			t.Errorf("error message %q, want the provider message preserved", got)
		}
		if after := log.chunksAfterError(); after != 0 {
			t.Errorf("%d chunks after the failure, want none", after)
		}
		if fin := log.finalFinish(); fin != "" {
			t.Errorf("failed stream finalized with finish %q, want none", fin)
		}
		reports := log.usageReports()
		if len(reports) != 1 {
			t.Fatalf("usage reports = %d, want the saved wire report on the failure chunk", len(reports))
		}
		if reports[0].InputTokens != 40 || reports[0].OutputTokens != 10 {
			t.Errorf("preserved totals (%d,%d), want the wire totals (40,10)", reports[0].InputTokens, reports[0].OutputTokens)
		}
	})
}

func TestUsageNormalization(t *testing.T) {
	t.Run("limits.token-budget-overlap", func(t *testing.T) {
		const overlapUsage = `{"prompt_tokens":105,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":100}}`
		raw := sse(textFrame("ok"), finishFrame("stop", overlapUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		req := chains.Mark(compositionRequest("cached overlap usage"), chains.Outcome{Hit: true, Tokens: 100})
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		u := assertSingleUsage(t, drain(t, p, req), false)
		if u.InputTokens != 5 || u.OutputTokens != 10 {
			t.Errorf("disjoint totals (in %d, out %d), want (5,10); cached tokens must not count twice inside the input total", u.InputTokens, u.OutputTokens)
		}
		if u.CachedInputTokens != 100 || u.CacheWriteTokens != 0 {
			t.Errorf("cache details (read %d, write %d), want (100,0); the provider reported no cache writes", u.CachedInputTokens, u.CacheWriteTokens)
		}
		if sum := u.InputTokens + u.CachedInputTokens + u.CacheWriteTokens + u.OutputTokens; sum != 115 {
			t.Errorf("token sum %d, want the wire prompt plus completion 115", sum)
		}
		use := chains.ApplyCacheUsage(*u, req)
		if use.CachedInputTokens != 100 || use.CacheWriteTokens != 0 {
			t.Errorf("folded cache details (read %d, write %d), want the reported (100,0); a matching store hit never duplicates the provider report", use.CachedInputTokens, use.CacheWriteTokens)
		}
		pricing := types.Pricing{Input: 1, CachedInput: 0.5, CacheWrite: 2, Output: 3}
		ledger := chains.NewLimitsState()
		ledger.Charge(use, pricing)
		if ledger.Cost() != 85 {
			t.Errorf("ledger cost %v, want the priced disjoint usage 85", ledger.Cost())
		}
		if got := ledger.Tokens(); got != 115 {
			t.Errorf("ledger tokens %d, want the wire total 115", got)
		}
	})

	t.Run("prompt_total_below_cached_clamps_to_zero", func(t *testing.T) {
		const invertedUsage = `{"prompt_tokens":50,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":100}}`
		raw := sse(textFrame("ok"), finishFrame("stop", invertedUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		req := compositionRequest("inverted cache usage")
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		u := assertSingleUsage(t, drain(t, p, req), false)
		if u.InputTokens != 0 {
			t.Errorf("InputTokens %d, want 0; a prompt total below the cached detail clamps the uncounted input to zero", u.InputTokens)
		}
		if u.CachedInputTokens != 100 || u.OutputTokens != 10 {
			t.Errorf("cache and output (read %d, out %d), want the reported (100,10)", u.CachedInputTokens, u.OutputTokens)
		}
	})

	t.Run("mark_on_total_missing_detail", func(t *testing.T) {
		const opaqueUsage = `{"prompt_tokens":105,"completion_tokens":10}`
		raw := sse(textFrame("ok"), finishFrame("stop", opaqueUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		req := chains.Mark(compositionRequest("cache hit without provider detail"), chains.Outcome{Hit: true, Tokens: 100})
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		// The provider total includes the prefix the mark names and
		// reports no cache category: the adapter reclassifies that share
		// out of the input count before the fold sees it.
		pricing := types.Pricing{Input: 1, CachedInput: 0.5, CacheWrite: 2, Output: 3}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		usageReports := 0
		for c, err := range mw(p.Generate)(ctx, req) {
			if err != nil {
				t.Fatalf("governed stream err = %v", err)
			}
			if c.Usage != nil {
				usageReports++
			}
		}
		if usageReports != 1 {
			t.Errorf("usage reports = %d, want exactly one", usageReports)
		}
		if got := st.Tokens(); got != 115 {
			t.Errorf("settled tokens = %d, want the reclassified total 115, not the doubled 215", got)
		}
		if got := st.Cost(); got != 85 {
			t.Errorf("settled cost = %v, want the priced disjoint usage 85", got)
		}
	})

	t.Run("hit_mark_on_reported_write", func(t *testing.T) {
		const writeUsage = `{"prompt_tokens":105,"completion_tokens":10,"cache_write_tokens":100}`
		raw := sse(textFrame("ok"), finishFrame("stop", writeUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		req := chains.Mark(compositionRequest("hit mark on the provider's cache write"), chains.Outcome{Hit: true, Tokens: 100})
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		u := assertSingleUsage(t, drain(t, p, req), false)
		if u.InputTokens != 5 || u.CachedInputTokens != 0 || u.CacheWriteTokens != 100 {
			t.Errorf("provider usage (in %d, read %d, write %d), want (5,0,100); the write detail is authoritative", u.InputTokens, u.CachedInputTokens, u.CacheWriteTokens)
		}
		pricing := types.Pricing{Input: 1, CachedInput: 0.5, CacheWrite: 2, Output: 3}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		for _, err := range mw(p.Generate)(ctx, req) {
			if err != nil {
				t.Fatalf("governed stream err = %v", err)
			}
		}
		if got := st.Tokens(); got != 115 {
			t.Errorf("settled tokens = %d, want the wire total 115, not the doubled 215", got)
		}
		if got := st.Cost(); got != 235 {
			t.Errorf("settled cost = %v, want 235; the provider's cache write prices the prefix once", got)
		}
	})

	t.Run("mark_above_prompt_total", func(t *testing.T) {
		const smallUsage = `{"prompt_tokens":50,"completion_tokens":10}`
		raw := sse(textFrame("ok"), finishFrame("stop", smallUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		req := chains.Mark(compositionRequest("mark wider than the prompt total"), chains.Outcome{Hit: true, Tokens: 100})
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		u := assertSingleUsage(t, drain(t, p, req), false)
		if u.InputTokens != 0 || u.CachedInputTokens != 50 {
			t.Errorf("reclassified usage (in %d, read %d), want (0,50); the move never exceeds the reported input", u.InputTokens, u.CachedInputTokens)
		}
		pricing := types.Pricing{Input: 1, CachedInput: 0.5, CacheWrite: 2, Output: 3}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		for _, err := range mw(p.Generate)(ctx, req) {
			if err != nil {
				t.Fatalf("governed stream err = %v", err)
			}
		}
		if got := st.Tokens(); got != 60 {
			t.Errorf("settled tokens = %d, want the wire total 60, not the inflated 110", got)
		}
		if got := st.Cost(); got != 55 {
			t.Errorf("settled cost = %v, want 55", got)
		}
	})

	t.Run("nonmatching_mark_on_reported_category", func(t *testing.T) {
		const detailedUsage = `{"prompt_tokens":105,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":100}}`
		raw := sse(textFrame("ok"), finishFrame("stop", detailedUsage), sseDone)
		p := fixtureProvider(t, proofCaps(func(c *types.Caps) { c.Cache = types.CacheExplicit }), &sseTransport{status: 200, raw: raw})
		// The store missed, so the mark names a cache write, but the
		// provider already reported the prefix as cached input and its
		// total excludes it. The provider's categories are authoritative:
		// the mark adds nothing and no token counts twice.
		req := chains.Mark(compositionRequest("write mark on a reported cache read"), chains.Outcome{Hit: false, Tokens: 100})
		req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.CacheBreak{}}})
		use := assertSingleUsage(t, drain(t, p, req), false)
		if use.InputTokens != 5 || use.CachedInputTokens != 100 || use.CacheWriteTokens != 0 {
			t.Errorf("provider usage (in %d, read %d, write %d), want (5,100,0)", use.InputTokens, use.CachedInputTokens, use.CacheWriteTokens)
		}
		folded := chains.ApplyCacheUsage(*use, req)
		if folded.CachedInputTokens != 100 || folded.CacheWriteTokens != 0 {
			t.Errorf("folded cache details (read %d, write %d), want the reported (100,0)", folded.CachedInputTokens, folded.CacheWriteTokens)
		}
		pricing := types.Pricing{Input: 1, CachedInput: 0.5, CacheWrite: 2, Output: 3}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := limit.Limits(types.RunLimits{MaxWallClock: time.Minute}, pricing)
		for _, err := range mw(p.Generate)(ctx, req) {
			if err != nil {
				t.Fatalf("governed stream err = %v", err)
			}
		}
		if got := st.Tokens(); got != 115 {
			t.Errorf("settled tokens = %d, want the wire total 115 with no doubled write", got)
		}
		if got := st.Cost(); got != 85 {
			t.Errorf("settled cost = %v, want 85; a mark write on the reported read must not stack", got)
		}
	})
}
