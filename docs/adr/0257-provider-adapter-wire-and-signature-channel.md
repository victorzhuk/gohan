# ADR-0257: Provider adapter wire and signature channel

Status: accepted

## Context

Most defects in `adapter/openai`, `adapter/anthropic`, and `adapter/internal/sse` violate existing provider-adapter requirements. Two items need a contract decision: how streamed chunks distinguish opaque reasoning signatures (Anthropic `signature_delta`) from human-readable thinking deltas, and how native compaction aligns with documented provider APIs.

## Decision

1. **Opaque reasoning signature channel.** Add a distinct signature delta kind/field to `types.ModelChunk`, zero-value compatible, so Anthropic `signature_delta` round-trips faithfully without mixing signature bytes into `DeltaReasoning` text. Assembly and next-request replay carry the signature on the distinct channel.
2. **Native compaction wire alignment.** Implement Responses API `input`/`output` replay for OpenAI and `/messages` `compaction` block replay for Anthropic. Gate compaction behind an explicit endpoint capability flag; refuse unsupported endpoints. Apply `noRedirects` and full credential resolution/validation in `NewProviderCompact` for both providers.
3. **Error redaction.** Pass the resolved credential token (never an empty-string match) into a local redactor applied to `ModelError.Code`, `ModelError.Err`, and SSE error messages across chat, embedding, and transcription paths in both adapters.
4. **Fail-closed `TenantKey`.** Return `types.ErrNoPrincipal` / `types.ErrNoProviderKey` before calling `keys.ProviderKey` whenever `profile.Keys == types.TenantKey` and principal is absent or `principal.Tenant == ""`. Refuse `New` when Anthropic configures deprecated static `APIKey` with `TenantKey`.
5. **Bounds and wire strictness.** Cap OpenAI embedding response bodies and aggregate staged tool-call count/bytes in both streams. Validate `input_audio` plain base64 and `wav`/`mp3`; reject `Extra["n"] != 1` and extra returned choices; require present embedding `index` and positive width; validate transcription fields and finite non-negative duration; reject oversized bodies rather than parsing truncated prefixes; reject cache subcounts exceeding reported `PromptTokens`.
6. **Usage and cancellation.** Merge Anthropic `message_delta` cumulative input/cache-read fields and reject negative counters. Check `context.Cause(ctx)` after every HTTP/body read boundary; retain completed OpenAI embedding batch usage alongside cancellation errors.
7. **Truncated batch settlement.** When `max_tokens` truncation leaves an unfinished block, `end` must not commit completed sibling calls that a truncation retry would re-execute; resolve the truncated batch before emitting completed siblings.
8. **SSE CR handling.** Terminate lines on standalone `\r` and suppress one immediately following `\n`, preserving existing EOF behavior.

## Consequences

- A root `types.ModelChunk` contract change carries conditional root publication, both adapter pin bumps, and isolated `just adapters-verify -- -mod adapter/openai -mod adapter/anthropic` qualification.
- Reasoning signatures and thinking text never share a channel; replay preserves both.
