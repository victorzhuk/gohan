# ADR-0217: Provider and store parity

Date: 2026-11-26
Status: Accepted (repair-provider-store-parity)

## Context

Compaction refusals had no portable sentinel: the memory store, the PostgreSQL adapter and the Redis adapter each declared a private error with the same message, so a caller could match a refusal only by substring. Provider and webhook `Retry-After` parsing diverged: OpenAI accepted nonpositive and expired values, Anthropic read dates against the process clock and the webhook accepted seconds only. Anthropic estimated missing usage with a local character rule that produced different token counts from OpenAI and erased provider-tool counts, and it emitted each completed tool call as the block closed instead of validating the batch. Both adapters read Server-Sent Events line by line with different limits and no multiline or CRLF handling.

## Decision

- **Shared refusal sentinels.** `stores.ErrCompactionPayload` and `stores.ErrCompactionConflict` are the only compaction publication refusals. Every session, audit and event compaction sink returns one of them, and a conflict never wraps `types.ErrVersionConflict`. `testkit/storetest` owns the conformance assertions for a malformed payload, a conflicting payload and an identical retry.
- **Renewal mechanics.** PostgreSQL lease renewal (decode, heartbeat instant, expiry, encode, persist) is one helper. State, token and generation guards and the transaction end stay at each caller.
- **Checkpoint clock.** `Checkpoints.Put` keeps using the store clock under `WithClock`. The existing clock requirement and its owner are unchanged.
- **Retry parsing.** `types.ParseRetryAfter` accepts positive seconds and future HTTP dates and rejects everything else, including expired dates, nonpositive seconds and duration overflow. OpenAI tries its rate-limit reset headers when `Retry-After` is absent or invalid. The webhook reads dates against its injected clock. Error classification stays with each adapter.
- **Usage estimate.** Both providers estimate missing usage with `tokens.Heuristic` over the original request and the streamed text and reasoning. Reported usage, the resolved credential identity and each provider's served or configured model version are preserved. Provider-tool counts are applied after the fallback record exists.
- **Batch validation.** Anthropic stages completed calls in block-index order and validates the complete batch at the terminal message decision before any executable call or successful finish. A malformed completed call refuses the batch as `ClassPermanent`. OpenAI keeps its whole-batch validation and defers the commit to `[DONE]` or clean EOF.
- **Frame decoding.** The root module owns non-public `adapter/internal/sse`. It joins `data` lines with a newline, strips one optional leading space, accepts CRLF, delivers a frame queued at EOF, caps a frame at 8 MiB and stops reading when the consumer stops. Termination rules stay in each adapter.
- **Release.** The frame package and the exported root symbols need a root release before `adapter/openai`, `adapter/anthropic`, `adapter/postgres` and `adapter/redis` can pin them. The release inventory marks those modules pending until then.

## Consequences

- A caller matches a compaction refusal with `errors.Is` against any store.
- An OpenAI stream that ends without `[DONE]`, a finish reason or a pending call fails with `ClassTransient` instead of reporting a reasonless finish. An Anthropic stream that ends before `message_stop` fails the same way, unless an open tool block reports `FinishMaxTokens` truncation.
- OpenAI tool calls and the finish reason arrive at `[DONE]` or clean EOF, so text and identity-only previews may already have streamed when a later frame fails.
- Anthropic usage without a provider report now carries an input estimate and the counts OpenAI reports for the same content.
- Workspace tests do not prove standalone release compatibility. Each adapter is verified with `GOWORK=off` and no replacement after the root release.

## References

- `openspec/specs/context/spec.md` - publication refusal sentinels.
- `openspec/specs/model/spec.md` - retry, usage and stream frame requirements.
- `core/stores/compaction.go`, `core/types/errors.go`, `adapter/internal/sse` - shared symbols.
- `testkit/storetest/compaction.go` - shared refusal conformance.
