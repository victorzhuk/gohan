# Repair verification gates

## Why

The gate understates its current milestone, repeats the module matrix and runs two benchmark regressions at different strictness levels. Transport test doubles and a weak flags assertion increase maintenance cost.

## What Changes

- Set the default gate to `M4` without changing the four admitted registry milestones.
- Share the frozen nineteen-leg matrix through a repo-owned producer and preserve pipeline failures.
- Preserve fixture-specific cancellation and replay controls when sharing equivalent doubles.
- Preserve `ci / bench` and the required `performance / gate` status, their inputs and per-command strictness.
- Establish CPython 3.12 as the planned tooling minor and install it before Python use.
- Assert the unsupported `SnapshotFlags` type and wrapped provider errors.
- Exercise the required exactly-once scenarios under load against provisioned Kafka, Temporal, and Zeebe engines.
- Attribute native child-run events on the parent's live and replayed streams without forwarding child-local content or terminal events.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

Clarify `subflows` propagation: parent subscribers receive only child cost warnings with child attribution. No new public event kind. Cover the existing live-engine scenarios without changing their contracts.

## Impact

ADR-0202 and ADR-0204 retain the admissions. The four outstanding rows block M4 until their executable scenarios pass. Report the provisioned raw M4 result separately from the all-legs harness and Python tooling evidence.
