# Proposal

## Why

Frozen rollout flags need consistent values across a run. Live emergency flags need trustworthy freshness before an effect. The flags contract names an OpenFeature bridge, but no bridge supplies provider evaluations to the existing port.

## What Changes

- Add `adapter/openfeature` over `github.com/open-feature/go-sdk v1.20.0` and implement `types.Flags`.
- Preserve the adapter's evaluation instant and the reason-derived default status in `types.Freshness`. Do not present an SDK fallback as a fresh provider value.
- Specify provider-outage behavior for frozen snapshots and live emergency controls.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `flags`: OpenFeature evaluation details and provider-outage behavior.

## Impact

The new adapter depends on the OpenFeature Go SDK. The existing flags port and `core` and `std` implementations remain unchanged. ADR-0195 records the bridge and freshness decision.
