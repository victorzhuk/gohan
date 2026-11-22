# ADR-0211: Transport fidelity for attachments, priority and authentication

Date: 2026-11-22
Status: Accepted (repair-transport-fidelity)

## Context

An `Image`, `Audio` or `File` block with neither a provider ID nor data encoded nothing and the request still went out, so the provider answered a question the caller never asked. OpenAI wrote `Options.Priority` into `extra_body` without evidence that any target gateway reads that field. Cache-break drop counts were reported through a log record in OpenAI and a counter in Anthropic. `httpapi` mapped every authenticator error to `401 gohan.no_principal`, so an identity backend outage looked like a credential rejection. The entropy paths in `httpapi` already failed closed, but nothing exercised them.

## Decision

- **Attachment refusal.** Assembly refuses a supported blob block with neither `Blob.ProviderID` nor `Data` before transport. OpenAI covers image, audio and file; Anthropic covers image and file. The failure is `*types.ModelError` with `ClassPermanent` and the provider name, and its message names only the block kind. Existing provider-ID, data-URI and base64 mappings are unchanged. Anthropic's unsupported-audio refusal keeps its `ClassPermanent` class.
- **Priority encoding.** OpenAI encodes a nonzero priority only in an explicitly configured top-level request field. The setting is `openai.Config.PriorityField`, beside the existing `AffinityHeader`: both are gateway wire mappings owned by the adapter, not shared `types.ModelProfile` capability claims. An unset field with zero priority preserves prior behavior. A nonzero priority without a field, a field naming an adapter-owned request field (every governed option key plus `metadata`), or a field colliding with an `Extra` key fails `ClassPermanent` before transport. Configured validation runs even when the current call carries no priority, so a misconfiguration cannot wait for the first prioritized call. The old `extra_body` write is deleted. The shared provider contract now records that a provider with a documented top-level field refuses the call instead of silently ignoring the option.
- **Cache-drop reporting.** Both adapters report `gohan.cache.breakpoints_dropped` through `types.TelemetryFrom(ctx)` with the model-profile attribute. OpenAI keeps its existing structured log record. The request context reaches OpenAI assembly so the counter travels in the run's context. Six breaks under a cap of four produce four ordered markers and a drop count of two.
- **Authentication classification.** The host marks an authenticator infrastructure failure by wrapping `httpapi.ErrAuthUnavailable`. The transport answers a fixed `gohan.authenticator_unavailable` problem with status 503, retryable kind, and fixed detail. The underlying error is neither rendered nor logged by the handler. Unclassified errors and principals without subject or tenant keep the existing `401 gohan.no_principal`. Neither branch calls a `Stack` method, and construction still panics without an authenticator. The 503 code is a fixed transport contract beside the existing not-found and method-not-allowed answers, not a catalog row: `ProblemOf` remains the only conversion for errors raised by the stack, and this failure never reaches it.
- **Entropy.** `randHex` and `synthKey` keep their fail-closed branches. A package-private entropy source and a test-only export let tests drive a read failure without adding a production injection surface. Go's `crypto/rand.Read` aborts the process on a failing reader, so the branches are unreachable through the standard reader exercise; the seam makes the intended behavior observable. `InvokeFlow` still refuses an empty session suffix before `Send`, and `ServeHTTP` still refuses a failed synthesized idempotency key before routing.

## Consequences

- A caller that relied on a block silently disappearing now gets a permanent error naming the kind. That is the intended compatibility break.
- A caller that sets `Priority` against OpenAI must configure `PriorityField` and a gateway that documents the field. The adapter makes no claim about which gateway consumes it.
- `openai.Config` gains one additive field. `httpapi` gains one exported sentinel and one fixed problem code. No shared profile type changes, so adapter modules pinned to a published root stay buildable in isolation.
- The drop counter becomes observable through the telemetry port for OpenAI as well as Anthropic; the log record remains for hosts without a telemetry port.
- Authentication outages are retryable 503s, and credential rejections keep their 401 mapping.

## References

- `openspec/specs/model/spec.md` - attachment resolvability, priority wire field and drop counts.
- `openspec/specs/identity/spec.md` - HTTP transport authentication.
- [ADR-0104](0104-model-timeouts-and-mid-stream-failure.md) - provider call failure classes.