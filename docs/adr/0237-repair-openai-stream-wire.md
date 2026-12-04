# ADR-0237: Repair the OpenAI stream wire

Status: accepted

## Decision

The OpenAI adapter sends `"stream": true` and `stream_options: {"include_usage": true}` on every chat-completions request, gateways included; an endpoint that rejects either key is unsupported. In-stream `error` frames are classified through the adapter's error classifier, and `delta.refusal` ends the stream with `FinishRefusal`. A caller cancellation during the send yields the context error itself in both provider adapters and never enters retry, failover or breaker accounting; the route keeps the endpoint's failure history instead of counting or resetting it. The adapter selects its token-limit field from `Config.MaxTokensField`: `max_tokens` by default, `max_completion_tokens` as the only opt-in. Both names are governed, and `Extra["metadata"]` is refused before transport because that entry carries run cost tags and is never content. The governed set grows through `types.IsGovernedModelOptionKey`. `GovernedModelOptionKeys` is deprecated and keeps `[9]string`.

## Consequences

Conforming endpoints now return SSE. A usage report with a nonzero input or output total replaces the estimate. Cost accounting uses the provider's cache details when present. A provider error that arrives mid-stream keeps its class instead of degrading to a reasonless transient failure. Caller cancellation no longer burns retry budget or poisons the breaker. Models that reject `max_tokens` become reachable through the opt-in. The default token-limit field stays `max_tokens`. `Config` grows one additive field and no port changes.
