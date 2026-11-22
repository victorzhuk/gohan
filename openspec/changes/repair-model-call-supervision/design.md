# Design

## Provider attempts

Wrap recipe primary and successor providers with the stack's stream supervision. Supervision remains inside middleware as ADR-0152 requires. Preserve recipe governance admissions and existing error classifications. Exercise first-chunk and idle expiration separately.

Place local admission at the actual selected provider attempt, inside retry, fallback, and hedge dispatch. The canonical chain lists limiter outside retry. Preserve its declared chain order while acquiring separately for each retry attempt. Do not treat an outer middleware invocation as proof that all routed providers were limited. The attempt must carry the actual selected profile and resolved provider credential ID to the admission point. `types.Credential` is caller authority, not `types.ProviderCredential`; the current runtime does not establish a provider-key context path.

Use an admission registry shared by calls that must share the same endpoint cap. Key it by profile name and provider credential ID, with one anonymous key per profile when the ID is absent. Do not include credential tokens in keys, labels, or logs. A positive `MaxInFlight` enables the cap. Zero disables it. Define and validate conflicting caps for the same key rather than silently reusing a semaphore with a different capacity. This is a local in-process limit, not the `QuotaPool` distributed rate limiter.

Acquire when the provider iterator is consumed, not when the iterator value is constructed. Release exactly once after the attempt stream ends, returns an error, is cancelled, or the consumer stops. Hold the slot while a slow consumer retains the stream. Queue acquisition observes caller cancellation and does not call the provider on cancellation. Do not use the provider idle timeout as a queue deadline: idle measures provider reads, not admission wait. Preserve existing retry and fallback rules and the no-retry-after-first-chunk rule.

Emit `gohan.model.inflight` and `gohan.model.queue_wait` through the existing telemetry contract with registered, allow-listed labels. Do not emit the credential ID as a metric label. Account for concurrent acquire and release and record waits for cancellation as well as successful admission.

## Explain preview

Construct the sample input from the same resolved profile, instructions, and tool specs used in execution. Use an empty sample history when no sample input exists. Share prompt insertion and pure request transformation with execution. For equal pure input, preserve the existing execution-preparation comparison and prompt-origin accounting.

Execution assembly can resolve blobs, read stores, and invoke a user-provided assembler. It is not safe to assume arbitrary callbacks are pure. Introduce an explicit opt-in preview mechanism for user assemblers. Never invoke an untrusted execution callback merely to preview it. If safe preview is unavailable, expose that state rather than silently presenting an empty request as a successful sample. For a supported preview, represent unresolved blob references deterministically without uploading, loading, or writing them. The preview performs no provider, uploader, store, or budget operation.

## Preset compatibility

Coordinate with `repair-native-run-limits` on the shared preset boundary. Keep `Preset.Options()` source-compatible. Do not replace run-limit middleware with the endpoint bulkhead. `WithoutLimits()` retains its documented limit-middleware and tool-step removal. Explicit named `WithLimits(flow, limits)` keeps its precedence independently of preset option order. Document whether the bulkhead follows this opt-out and test that choice consistently; use the existing limit opt-out for the preset-installed bulkhead.

## Verification

Use blocking provider iterators and barriers. Prove caps during active streams, early exit, failures, queued cancellation, retries, fallback, and concurrent hedges to different profiles. Verify actual endpoint and credential selection, independent keys, zero cap, conflicting caps, metrics, and no credential label. Preserve the same-input Explain comparison for safe pure assembly and add uploader, store, and side-effectful assembler counters. Test unavailable preview explicitly. Register exact delta scenarios without removing existing ones.

Run targeted core, `std/limit`, routing, retry, hedge, telemetry, and preset lanes. Run `task lint`, `task spec`, and `task test` before closure. Retain the performance gate rather than automatically changing baselines to accept overhead.
