# Tasks

## 1. Decision record

- [x] 1.1 Write `docs/adr/0257-provider-adapter-wire-and-signature-channel.md` specifying the opaque reasoning-signature chunk representation and the supported native compaction wire/endpoint contract for OpenAI and Anthropic. Verify numbering follows `0256`.

## 2. Shared SSE parser

- [x] 2.1 Update `adapter/internal/sse/sse.go:111` to treat CR as a line ending and suppress one following LF, preserving EOF behavior. Add CR-only and CRLF framing tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./adapter/internal/sse/...`.

## 3. OpenAI adapter (`adapter/openai/`)

- [x] 3.1 Redact resolved credentials from all provider-controlled error fields (`errors.go:50`, `stream.go:256`, `unary.go:66-68` HTTP-success error envelope, embed/transcribe paths; add JSON-body echo and offline unary redaction witnesses). Fail closed under `TenantKey` when principal or tenant is empty (`openai.go:284`). Fix `compact.go:39,84,119` redirect policy, credential resolution/validation, and wire shape per ADR-0257.
- [x] 3.2 Fix inline audio plain base64 and `wav`/`mp3` validation (`request.go:294,330`), refuse multi-choice `Extra["n"]` and validate single choice on both stream and unary decoders (`request.go:234`, `stream.go:58,263,334`, `unary.go:70-74` must reject extra returned choices), cap embedding response body and aggregate staged tool accumulators (`embed.go:337`, `stream.go:334,372`), reject cache subcounts that exceed the reported `PromptTokens` total (`stream.go:48-55,550-572`), recheck `context.Cause(ctx)` after I/O while keeping completed embedding usage (`openai.go:255`, `transcribe.go:148,321`, `embed.go:130`), require present embedding `index` and positive width (`embed.go:188,374`), and validate transcription fields/duration bounds/oversized rejection (`transcribe.go:333,349,376`). Verify with `timeout 2m go -C adapter/openai test -timeout 2m -race -p 2 ./...`.

## 4. Anthropic adapter (`adapter/anthropic/`)

- [x] 4.1 Redact resolved credentials from HTTP and SSE error fields (`errors.go:117`, `stream.go:543`). Fail closed under `TenantKey` when principal/tenant is empty and refuse deprecated static `APIKey` with `TenantKey` (`anthropic.go:76,127,137`). Parse `x-ratelimit-reset-*` headers with `Retry-After` precedence (`errors.go:14`). Align the endpoint helper and body builder (`compact.go:72,79`) per ADR-0257.
- [x] 4.2 Merge cumulative `message_delta` input/cache-read usage and reject negative counts (`stream.go:296,439`). Handle parameterless completed tools as `{}`, require non-empty ID/name, give refusal precedence over calls, and cap aggregate staged accumulators (`stream.go:159,222,319,411`). Resolve a truncated batch before emitting completed sibling calls: when `max_tokens` truncation leaves an unfinished block, `end` (`stream.go:159-195`) must not commit completed siblings that a truncation retry would re-execute; add a mixed truncated-batch offline witness. Emit opaque reasoning signatures over the distinct channel from ADR-0257 (`stream.go:374`, updating `send_test.go:306`). Verify with `timeout 2m go -C adapter/anthropic test -timeout 2m -race -p 2 ./...`.

## 5. Integration check

- [x] 5.1 Bind `model.reasoning-signature-separate` through assembly and next-request replay. Exercise `model.compaction-wire-compatible` with offline fixtures for each provider, including unsupported endpoint refusal. Register new scenario IDs in `openspec/scenarios.json`, regenerate `docs/design/types.md`, run `just lint`, `just spec`, and verify offline conformance tests in both adapters. When the root chunk contract changes, carry the conditional root publication, both adapter pin bumps, and isolated `just adapters-verify -- -mod adapter/openai -mod adapter/anthropic` qualification (aligned with `tools/adapterverify/main.go:147`) from `proposal.md` before closing.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
