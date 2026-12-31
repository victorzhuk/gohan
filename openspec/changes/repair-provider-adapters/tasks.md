# Tasks

## 1. Decision record

- [ ] 1.1 Write `docs/adr/0257-provider-adapter-wire-and-signature-channel.md` specifying the opaque reasoning-signature chunk representation and the supported native compaction wire/endpoint contract for OpenAI and Anthropic. Verify numbering follows `0256`.

## 2. Shared SSE parser

- [ ] 2.1 Update `adapter/internal/sse/sse.go:111` to treat CR as a line ending and suppress one following LF, preserving EOF behavior. Add CR-only and CRLF framing tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./adapter/internal/sse/...`.

## 3. OpenAI adapter (`adapter/openai/`)

- [ ] 3.1 Redact resolved credentials from all provider-controlled error fields (`errors.go:50`, `stream.go:256`, embed/transcribe paths; add JSON-body echo tests). Fail closed under `TenantKey` when principal or tenant is empty (`openai.go:284`). Fix `compact.go:39,84,119` redirect policy, credential resolution/validation, and wire shape per ADR-0257.
- [ ] 3.2 Fix inline audio plain base64 and `wav`/`mp3` validation (`request.go:294,330`), refuse multi-choice `Extra["n"]` and validate single choice (`request.go:234`, `stream.go:58,263,334`), cap embedding response body and aggregate staged tool accumulators (`embed.go:337`, `stream.go:334,372`), recheck `context.Cause(ctx)` after I/O while keeping completed embedding usage (`openai.go:255`, `transcribe.go:148,321`, `embed.go:130`), require present embedding `index` and positive width (`embed.go:188,374`), and validate transcription fields/duration bounds/oversized rejection (`transcribe.go:333,349,376`). Verify with `timeout 2m go -C adapter/openai test -timeout 2m -race -p 2 ./...`.

## 4. Anthropic adapter (`adapter/anthropic/`)

- [ ] 4.1 Redact resolved credentials from HTTP and SSE error fields (`errors.go:117`, `stream.go:543`). Fail closed under `TenantKey` when principal/tenant is empty and refuse deprecated static `APIKey` with `TenantKey` (`anthropic.go:76,127,137`). Parse `x-ratelimit-reset-*` headers with `Retry-After` precedence (`errors.go:14`). Align `compact.go:70` per ADR-0257.
- [ ] 4.2 Merge cumulative `message_delta` input/cache-read usage and reject negative counts (`stream.go:296,439`). Handle parameterless completed tools as `{}`, require non-empty ID/name, give refusal precedence over calls, and cap aggregate staged accumulators (`stream.go:159,222,319,411`). Emit opaque reasoning signatures over the distinct channel from ADR-0257 (`stream.go:374`, updating `send_test.go:306`). Verify with `timeout 2m go -C adapter/anthropic test -timeout 2m -race -p 2 ./...`.

## 5. Integration check

- [ ] 5.1 Bind `model.reasoning-signature-separate` through assembly and next-request replay. Exercise `model.compaction-wire-compatible` with offline fixtures for each provider, including unsupported endpoint refusal. Register new scenario IDs in `openspec/scenarios.json`, regenerate `docs/design/types.md`, run `just lint`, `just spec`, and verify offline conformance tests in both adapters.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
