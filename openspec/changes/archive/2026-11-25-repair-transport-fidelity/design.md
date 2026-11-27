# Design

## Attachment mapping

Return `*types.ModelError` with `ClassPermanent` and the provider name when an otherwise supported blob has neither provider ID nor data. Name its kind without including content. The refusal occurs before transport. Preserve successful mappings and Anthropic's existing `ClassPermanent` unsupported-audio behavior.

## Priority

Add an optional OpenAI profile setting for a documented top-level priority field. An unset option preserves existing behavior. A nonzero priority without a configured field fails `ClassPermanent` before transport. Validate the configured field against all adapter-owned fields, including fields written conditionally, and reject a collision with `Extra`. Never overwrite a governed value or allow `Extra` to overwrite priority. Test configured encoding, absent configuration and both collision cases on the raw request path.

The current model contract permits priority to be mapped or ignored with a build warning. This change chooses a stricter OpenAI-specific call-time refusal. It does not change the behavior of other providers. Do not claim a gateway accepts a field without a verified provider contract.

## Cache breaks

Anthropic already counts `state.dropped` through `gohan.cache.breakpoints_dropped`. OpenAI currently emits a structured log with the count, not a telemetry counter. Preserve existing reporting and add count telemetry to OpenAI using `types.TelemetryFrom(ctx)`, as Anthropic does. Pass the request context into assembly where needed. Do not require a cross-module helper. For six explicit breaks with cap four, assert four markers and a drop count of two for each adapter. Also cover the no-drop path and existing cache modes.

## HTTP authentication and entropy

The `Authenticator` is host supplied. Classify only an explicit infrastructure error as unavailable. Keep all unclassified errors and invalid principals as 401 for compatibility. Return a fixed 503 problem without exposing the underlying error. No stack method runs on either failure. Update the existing HTTP authentication requirement and its original rejection scenario rather than contradicting it.

`randHex` returns an empty string on entropy failure, but `InvokeFlow` checks it and returns an error before `Send`. `synthKey` already returns an error before routing. Preserve both fail-closed paths and test them with a controlled entropy failure without changing production semantics or adding a public seam.

## Verification

Each scenario has one binding owner. Test both provider implementations separately where applicable. Run targeted provider and HTTP adapter lanes and `task api:check` for any public profile change. Close with `task lint`, `task spec` and `task test`.
