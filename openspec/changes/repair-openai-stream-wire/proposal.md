# Proposal

## Why

The OpenAI adapter never asks for a stream. `assembleBody` sends no `"stream": true` and no `stream_options`, so a real OpenAI-compatible server answers with one JSON body while the adapter waits for SSE frames. Reported usage never arrives and every call falls back to the estimate. Callers cannot fix this: `stream` is a governed key and `Extra` refuses it. The fixtures always answer SSE, so the suite never sees the defect.

Three more wire gaps ride along. An in-stream `{"error": ...}` frame decodes as an empty `wireChunk` and is skipped, so the provider's error class and message are lost. `delta.refusal` is not decoded at all. A caller cancellation during `Transport.Do` is wrapped as `ClassTransient`, so the retry policy retries it and the breaker counts it, both for a caller that already went away. Newer OpenAI models also reject `max_tokens` and require `max_completion_tokens`, which the adapter cannot send.

## What Changes

- Send `"stream": true` and `stream_options: {"include_usage": true}` on every OpenAI chat-completions request, gateways included. Membership in the governed set moves to `types.IsGovernedModelOptionKey`, so `stream_options` and `max_completion_tokens` join it while `types.GovernedModelOptionKeys` keeps its `[9]string` signature and is deprecated.
- Decode in-stream error frames and classify them by code and type through the adapter's error classifier. Map `delta.refusal` to `FinishRefusal`, with pending arguments abandoned and a later finish reason ignored.
- Surface caller cancellation as the context error itself, never a classified `*ModelError`; retry, failover and breaker accounting never see it, and the route's breaker accounting becomes cancellation-neutral. Apply the same rule to the Anthropic send path, which shares the defect.
- Add `Config.MaxTokensField` to the OpenAI adapter: empty or `max_tokens` uses `max_tokens`. Set `max_completion_tokens` to opt in. Construction rejects every other value. Both field names are governed, so static `Extra` collisions fail `Build` and dynamic ones fail before transport. The request emits only the selected spelling.
- Refuse `Extra["metadata"]` as `ClassPermanent` before transport: the body entry carries the run's cost tags and is never content (ADR-0159).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `model`: the OpenAI request asks for a stream with usage; in-stream error and refusal frames are classified; caller cancellation is not a retryable failure; the token-limit wire field is selectable.

## Impact

`adapter/openai` request assembly and stream decoding change; `adapter/anthropic` gains the cancellation check. `Config` grows one additive field, and `types.IsGovernedModelOptionKey` gains `stream_options` and `max_completion_tokens` while the array-returning function stays compatible and deprecated. The `adapter/openai` `Config` growth is a `#### Breaking` changelog row. No port changes, no stored shapes, no migration.
