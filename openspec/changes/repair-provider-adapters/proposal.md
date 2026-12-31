# Proposal

## Why

Provider adapters (`adapter/openai`, `adapter/anthropic`, and shared `adapter/internal/sse`) contain 3 high and 12 medium/low security, wire-protocol, and accounting defects at baseline `4356bc5`. Provider-controlled error messages and codes are copied without redacting credentials; chat `TenantKey` mode can fall back to platform credentials (and Anthropic's deprecated static key ignores tenant); `NewProviderCompact` bypasses redirect policy and credential selection; both native compaction adapters use incompatible wire shapes; OpenAI inline audio sends invalid `data:` URIs/MIME subtypes and mixes multi-choice `Extra["n"]` streams; embedding responses and staged tool accumulators have unbounded memory; cancellation can turn into provider errors or drop completed embedding usage; embedding validation accepts absent `index`/zero-width vectors; transcription accepts invalid durations and incomplete envelopes; Anthropic drops `message_delta` input/cache-read usage, rejects parameterless tools, emits calls before refusal check, mixes opaque reasoning signatures onto `DeltaReasoning`, and ignores `x-ratelimit-reset-*`; and the shared SSE parser mishandles CR-only line endings.

Findings owned here: `adp5-1`, `adp5-2`, `adp5-3`, `adp5-25`, `adp5-26`, `adp5-27`, `adp5-28`, `adp5-29`, `adp5-30`, `adp5-31`, `adp5-32`, `adp5-33`, `adp5-34`, `adp5-47`, `adp5-48` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- Redact resolved credentials from all provider-controlled error fields (JSON messages/codes, HTTP error bodies, SSE error frames) in `adapter/openai/{errors,stream}.go` and `adapter/anthropic/{errors,stream}.go`.
- Fail closed under `types.TenantKey` when principal or tenant is empty in `adapter/openai/openai.go` and `adapter/anthropic/anthropic.go`; reject static-only `APIKey` configuration under `TenantKey`.
- Fix `adapter/openai/compact.go` to apply `noRedirects` and resolve/validate credentials using the effective compaction profile `Keys`. Align native compaction wire shapes in `adapter/openai/compact.go` and `adapter/anthropic/compact.go` (or gate compaction explicitly to compatible endpoints per ADR-0257).
- `adapter/openai`: encode inline audio as plain base64 with `wav`/`mp3` validation; refuse multi-choice `Extra["n"]` and validate a single choice in decoding; cap embedding response body bytes and aggregate staged tool accumulators; recheck `context.Cause(ctx)` after each I/O boundary and preserve completed embedding usage on cancel; require present embedding `index` and positive width; validate transcription field presence, duration bounds, and reject oversized bodies.
- `adapter/anthropic`: merge authoritative cumulative `message_delta` input/cache-read usage and reject negative counts; treat parameterless completed tool calls as `{}`, require non-empty call ID/name, enforce refusal precedence over executable calls, and cap aggregate staged tool accumulators; carry opaque reasoning signatures distinctly through model chunks and message assembly (ADR-0257); parse `x-ratelimit-reset-*` headers with `Retry-After` precedence.
- `adapter/internal/sse`: treat CR as a line ending and suppress one following LF per WHATWG SSE parsing rules.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `model`: distinct representation for opaque reasoning signatures in streamed model chunks and explicit contract for native compaction wire/endpoint compatibility.

## Impact

- Reserves **ADR-0257**.
- Disjoint package ownership (`adapter/internal/sse/`, `adapter/openai/`, `adapter/anthropic/`); runs in parallel with other Wave 4 changes.
- After root changes (if any chunk representation grows) publish, bump `adapter/openai` and `adapter/anthropic` pins and verify via `just adapters-verify -- -mod adapter/openai -mod adapter/anthropic`.
