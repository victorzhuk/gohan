# Tasks

## 1. Supervised model attempts

- [ ] 1.1 Apply stream supervision to recipe primary and successor providers. Preserve recipe governance and ADR-0152 stream ownership.
- [ ] 1.2 Test first-chunk and idle timeouts, error classes, cancellation, and successor routing with observable scripted streams.

## 2. Per-attempt bulkhead

- [ ] 2.1 Carry the selected profile and resolved provider credential ID to each provider attempt. Do not use caller credentials as provider credentials. Define conflict handling for incompatible caps on one key.
- [ ] 2.2 Enforce positive `MaxInFlight` per profile and credential key for native and recipe calls. Acquire on iterator consumption and release once on every termination path. Respect caller cancellation while queued. Preserve canonical chain ordering and per-attempt retry, fallback, and hedge behavior.
- [ ] 2.3 Emit the registered in-flight gauge and queue-wait histogram with allowed labels. Test success and cancelled waits without exposing credential IDs.
- [ ] 2.4 Integrate the preset-installed bulkhead without replacing run-budget middleware. Preserve `Preset.Options()`, `WithoutLimits()`, and named overrides as specified by `repair-native-run-limits`.
- [ ] 2.5 Test active streaming occupancy, early consumer exit, provider errors, cancellation, retry, fallback, hedge, zero cap, independent endpoints and credentials, and conflicting caps. Observe provider entry and slot release.

## 3. Side-effect-free Explain

- [ ] 3.1 Build the preview from resolved profile, instructions, tools, and sample history. Share pure preparation and prompt insertion with execution.
- [ ] 3.2 Add an explicit safe preview contract for user assemblers. Report unavailable preview rather than invoking an arbitrary callback. Represent blobs without provider or store operations.
- [ ] 3.3 Preserve the existing same-input execution comparison for safe pure assembly. Assert prompt origins, uploader calls, store reads and writes, callback effects, and budget use. Test the unavailable-preview path.

## 4. Contracts and closure

- [ ] 4.1 Register and bind each delta scenario to exact test subtests. Preserve existing chain, model, telemetry, and Explain scenarios.
- [ ] 4.1a Reconcile the `chains` contract prose with unavailable safe previews while retaining prompt accounting and supported-sample guarantees.
- [ ] 4.2 Update the applicable ADR, architecture and API documentation, and changelog. Record the local versus distributed limiter boundary.
- [ ] 4.3 Run targeted core, preset, `std/limit`, routing, retry, hedge, and telemetry tests. Run the applicable performance gate without automatically revising baselines.
- [ ] 4.4 Run `task lint`, `task spec`, and `task test`. Resolve failures before closure.
