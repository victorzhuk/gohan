# ADR-0195: OpenFeature flags bridge

Date: 2026-11-17
Status: Proposed (m4-openfeature-flags)

## Context

The flags contract separates frozen rollout values from live emergency controls. ADR-0078 defines their evaluation and snapshot rules. ADR-0079 requires stale or defaulted emergency state to suspend new effects. The flags spec names an OpenFeature bridge that exposes provider freshness instead of silent SDK defaults.

A provider can evaluate a value that equals the caller's supplied default. A missing evaluation can also return that value. Value equality alone cannot distinguish these cases.

## Decision

Add `adapter/openfeature` over `github.com/open-feature/go-sdk v1.20.0`. Implement the existing `types.Flags` port without changing `core` or `std`. Use detailed evaluations to read the provider reason and to stamp `types.Freshness.EvaluatedAt` from the adapter's own clock at the instant a successful evaluation returns. The SDK's `ProviderResolutionDetail` carries `Reason`, `Variant` and `FlagMetadata` and no evaluation instant, so the stamp is the adapter's observation and never provider-supplied.

An evaluated default is represented according to its evaluation reason. A missing evaluation must not appear as a successful fresh evaluation. Mark an SDK fallback as `FromDefault` with a zero `EvaluatedAt`, and never fabricate a successful evaluation instant for it. Use the SDK memory provider in tests.

Keep existing frozen snapshots during outages. Apply the existing freshness wait and denial rules to stale or defaulted live emergency evaluations.

## Consequences

- OpenFeature providers can supply the existing flags port without a new core method.
- Live effects do not proceed on an SDK fallback presented as a fresh provider value.
- An outage can suspend a live effect until fresh state arrives or the control wait expires.

## References

- `openspec/specs/flags/spec.md:25-34`: flags port and freshness fields.
- `openspec/specs/flags/spec.md:39-44`: flag classes, freshness and the OpenFeature bridge.
- `openspec/specs/flags/spec.md:58-65`: frozen snapshot replay.
- `openspec/specs/flags/spec.md:85-92`: live freshness, suspension and denial.
- `github.com/open-feature/go-sdk v1.20.0`, `openfeature/provider.go`, `ProviderResolutionDetail`.
- `docs/adr/0078-flags-a-core-flags-port-with-two-classes-frozen-rollout.md`.
- `docs/adr/0079-stale-emergency-control-state-beyond-a-freshness-limit-or.md`.
