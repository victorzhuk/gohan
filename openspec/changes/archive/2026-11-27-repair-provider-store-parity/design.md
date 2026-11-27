# Design

## Stores

Export `stores.ErrCompactionPayload` and `stores.ErrCompactionConflict` from `core/stores/compaction.go`. Replace private duplicates in PostgreSQL and Redis. Apply the sentinels to memory and PostgreSQL session and audit stores, and memory, PostgreSQL and Redis event stores. Neither sentinel wraps `types.ErrVersionConflict`. Share conformance assertions for malformed payload, conflicting payload and identical retry. Keep each engine's ordinary regression tests. Replace PostgreSQL substring assertions with `errors.Is`.

In PostgreSQL `runs.go`, share renewal mechanics in a helper that takes `ctx`, the transaction, row, instant and TTL. Keep generation, token and state guards at each caller. Preserve transactional error handling.

`Checkpoints.Put` already uses `db.now` when `WithClock` is configured. Keep `stores.checkpoint-expiry-store-clock` and its existing owner. Add PostgreSQL tests for fixed clock with TTL, explicit expiry override, zero TTL and refusal at expiry. Inspect the persisted expiry or observable refusal. Do not infer that the decoded payload contains the SQL expiry column.

## Providers

Add `ParseRetryAfter(h http.Header, now time.Time) (time.Duration, bool)` in `core/types/errors.go`. Accept positive seconds and future HTTP dates. Reject absent or malformed values, nonpositive seconds, expired dates and duration overflow. OpenAI must still try its reset headers when `Retry-After` is absent or invalid. The webhook must use its injected clock. Preserve provider-specific error classifications.

Use the original request, streamed output and `tokens.Heuristic` for missing usage. Compare token counts and `Estimated`, not whole usage records. Preserve each provider's resolved credential ID and own served or configured model version. Initialize fallback usage before counting provider tool calls. Never erase reported usage.

At Anthropic's terminal message decision, stage completed calls in block-index order. Validate the complete batch before emitting executable calls or a successful finish. A malformed completed call refuses the batch as `ClassPermanent`. Preserve identity-only previews, forced output as text and truncation semantics for open blocks.

The root module owns non-public `adapter/internal/sse`. OpenAI and Anthropic are its two consumers. The frame package joins multiline `data` fields with newline, removes at most one optional leading space, handles CRLF and delivers the final queued frame at EOF. Its aggregate frame limit is 8 MiB. It stops reading when the iterator consumer stops. Pass frame bytes to decoders without a string round trip.

Anthropic accepts a recognized `message_delta` stop reason followed by `message_stop` as normal completion. It validates the staged batch before emitting calls or a successful finish. Premature EOF fails, except an open tool block stays non-executable and retains `FinishMaxTokens` truncation.

OpenAI stages calls and finish when it reads a recognized finish reason. It commits them only at `[DONE]` or clean EOF. Retain trailing usage and emit it once. An unknown reason, malformed frame or provider error before commit produces an error without executable calls or successful finish. Text and identity-only previews can already have streamed. A reasonless `[DONE]` does not invent a reason. EOF or `[DONE]` with still-unfinished calls abandons them with `FinishMaxTokens`. EOF without terminal evidence or pending calls fails.

## Verification and release

Run targeted short tests for `core/types`, `core/stores`, `testkit/storetest`, `std/notify/webhook`, `adapter/internal/sse`, OpenAI and Anthropic. Bound each test process and use `-p 2`. Run both real storage lanes with a working container runtime: `go -C adapter/postgres test -p 2 -tags full -timeout 10m ./...` and `go -C adapter/redis test -p 2 -tags full -timeout 10m ./...`. A skipped tagged scenario is not a pass.

The shared frame package and exported root symbols require a follow-on root release and adapter pin updates. Verify each affected adapter with `GOWORK=off` against its published root pin and without a replacement before its standalone release. Workspace tests do not establish standalone release compatibility.
