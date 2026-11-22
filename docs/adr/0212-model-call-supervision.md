# ADR-0212: Model call supervision and safe previews

Date: 2026-11-22
Status: Accepted (repair-model-call-supervision)

## Context

Recipe primary streams lacked the supervision already applied to successor streams. `MaxInFlight` did not govern each selected provider attempt. `Explain` could invoke execution assembly that reads stores or uploads blobs.

## Decision

- **Recipe streams.** Supervise both primary and successor provider streams with the existing first-chunk and idle timeout classifications. Supervision stays inside middleware around the provider. ADR-0152's stream ownership and bounded buffering remain unchanged.
- **Per-attempt admission.** Presets install a local bulkhead for each provider attempt, including retries, fallbacks and hedges. The selected profile and provider credential identity form the key. A missing identity uses the profile's shared anonymous key. Credential tokens are not keys or metric labels. A positive `MaxInFlight` sets the cap, zero disables it, and conflicting caps for one key are invalid.
- **Stream lifetime.** Admission occurs when the iterator is consumed. The attempt holds its slot until the stream terminates, including errors, cancellation and early consumer exit. A cancelled waiter does not invoke the provider. Provider idle timeouts do not set queue deadlines.
- **Boundary and metrics.** The bulkhead is in-process concurrency admission, not the distributed `QuotaPool` rate limiter. `gohan.model.inflight` reports occupancy and `gohan.model.queue_wait` records successful and cancelled waits, with profile labels only. `WithoutLimits()` omits preset-installed admission without replacing run-budget middleware.
- **Safe Explain.** Explain uses resolved profile, instructions, tools and sample history through an explicit safe preview. It never invokes an arbitrary execution assembler as a preview. Without a safe preview it reports the sample unavailable. A supported preview shares pure preparation and prompt insertion with execution, preserves prompt origins, and represents unresolved blob references deterministically without loading them. It performs no provider, upload, store or budget operation.

## Consequences

- A positive `MaxInFlight` can delay provider attempts until a stream releases its slot.
- Different profiles or provider credential identities have independent local caps. The cap does not coordinate processes.
- Explain samples are available only when a flow provides a safe preview. Supported samples match execution preparation for the same pure input.

## References

- [ADR-0152](0152-stream-ownership-buffering-and-the-run-worker.md) - stream ownership and provider buffering.
- [ADR-0207](0207-native-run-limits.md) - run limits and preset opt-out.
- `std/limit` - local attempt admission.
- `std/telemetry` - model admission metrics.
