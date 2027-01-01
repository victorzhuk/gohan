# Design

## Context

Most defects in `adapter/openai`, `adapter/anthropic`, and `adapter/internal/sse` violate existing provider-adapter requirements (`model/spec.md:380-425`). Two items require a contract decision: how streamed model chunks distinguish opaque reasoning signatures (Anthropic `signature_delta`) from human-readable thinking deltas (`DeltaReasoning`), and how native compaction (`openai/compact.go`, `anthropic/compact.go`) aligns with documented provider APIs (`/responses/compact` returning `output` vs Chat Completions `messages`, and Anthropic `/messages` `compaction` blocks vs `/messages/compact`).

**ADR reservation:** `ADR-0257`.

## Decisions

- **Error redaction helper:** Pass the resolved credential token (never empty-string match) into a local redactor applied to `ModelError.Code`, `ModelError.Err`, and SSE error messages across chat, embedding, and transcription paths in both adapters. Test with JSON error bodies echoing the bearer/API key.
- **Fail-closed `TenantKey`:** In both `openai.Provider.resolveKey` and `anthropic.resolveKey`, return `types.ErrNoPrincipal` / `types.ErrNoProviderKey` before calling `keys.ProviderKey` whenever `profile.Keys == types.TenantKey` and principal is absent or `principal.Tenant == ""`. Refuse `New` when Anthropic configures deprecated static `APIKey` with `TenantKey`.
- **Native compaction wire alignment:** Decide in ADR-0257 between implementing Responses API `input`/`output` replay (OpenAI) + `/messages` `compaction` block replay (Anthropic) vs gating compaction behind an explicit endpoint capability flag. Either choice must apply `noRedirects` and full credential resolution/validation in `NewProviderCompact`.
- **Opaque reasoning signature channel:** Add a distinct signature delta kind/field (zero-value compatible) to `types.ModelChunk` (ADR-0257) so Anthropic `signature_delta` round-trips faithfully without mixing signature bytes into `DeltaReasoning` text.
- **Bounds & wire strictness:** Cap OpenAI embedding HTTP response bodies and aggregate staged tool-call count/bytes in both OpenAI and Anthropic streams. Validate OpenAI `input_audio` plain base64 and `wav`/`mp3` formats, reject `Extra["n"] != 1`, require present `index` and positive vector dimension before fixing batch width, validate transcription required fields + finite non-negative duration before `time.Duration` conversion, and reject oversized bodies rather than parsing truncated prefixes.
- **Usage & cancellation:** Merge Anthropic `message_delta` cumulative input/cache-read fields when present and reject negative counters. Check `context.Cause(ctx)` after every HTTP/body read boundary; retain completed OpenAI embedding batch usage alongside cancellation errors.
- **SSE CR handling:** Update `adapter/internal/sse/sse.go` to terminate lines on standalone `\r` while suppressing a single immediately following `\n`, preserving existing EOF behavior.

## Verification

Run `timeout 2m go test -timeout 2m -race -p 2 ./adapter/internal/sse/...`, `timeout 2m go -C adapter/openai test -timeout 2m -race -p 2 ./...`, and `timeout 2m go -C adapter/anthropic test -timeout 2m -race -p 2 ./...`. Include JSON credential-echo redaction, missing-tenant `TenantKey`, compaction redirect, multi-choice rejection, zero-arg Anthropic tool, refusal precedence, cumulative `message_delta`, signature round-trip, and CR-only SSE tests. Run `just lint` and `just spec`.
