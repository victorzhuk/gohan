# Proposal

## Why

`core/native_flow.go:25-48` supervises the successor stream but passes the recipe primary's `Generate` directly. A stalled primary therefore misses the stack's first-chunk and idle supervision.

`std/limit/model.go` implements a local endpoint semaphore, but `ModelProfile.MaxInFlight` is not wired to production calls. Its constructor gives every endpoint in one limiter the same cap. The model chain supports retries, fallback, and hedge attempts, so one outer acquisition cannot enforce each selected endpoint's cap.

`core/explain.go:73` invokes execution assembly with an empty input. The execution assembler can read stores or call `BlobUploader` (`core/native_effects.go:31`, `core/native_assemble_blobs.go:22-35`). A debug read can therefore have effects and omit resolved request inputs.

## What Changes

- Apply the same stream supervision to recipe primary and successor provider attempts without changing the recipe governance boundary.
- Enforce each positive `MaxInFlight` at the selected provider attempt. Hold a slot until stream iteration ends, including early consumer exit, errors, and cancellation. Keep retry, fallback, and hedge accounting independent.
- Key local admission by selected profile and resolved provider credential ID. Do not confuse provider credentials with caller `types.Credential`. An absent provider credential ID uses a shared anonymous key for that profile. Zero disables the profile bulkhead.
- Emit the declared in-flight gauge and queue-wait histogram with allowed labels. A queued call respects caller cancellation. Do not invent an idle-timeout queue policy.
- Make `Explain` a side-effect-free preview using resolved profile, instructions, tools, and sample history. Use a deterministic blob representation without uploads or store access. An arbitrary user assembler cannot be assumed pure: call it only through an explicit safe preview contract. Report unavailable samples explicitly when no safe preview exists.

## Capabilities

### Modified Capabilities

- `model`: supervised recipe attempts and per-attempt local bulkhead.
- `telemetry`: observable local bulkhead metrics.
- `chains`: side-effect-free resolved-input preview.

## Impact

Core model and Explain wiring, `std/limit`, preset model-chain composition, telemetry, and applicable docs change. A positive `MaxInFlight` becomes effective and can delay calls. Coordinate preset integration with `repair-native-run-limits`: preserve `Preset.Options()`, `WithoutLimits()`, independent named flow overrides, and run-budget middleware. Add scenarios without removing existing assertions or weakening prompt accounting.
