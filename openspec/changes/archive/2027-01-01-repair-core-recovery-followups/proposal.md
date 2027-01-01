# Proposal

## Why

Grill 6 found 7 defects (4 high) in the core recovery and resume settlement seams after the Wave 2 repairs (`repair-permission-authority-and-erasure`, `repair-core-lifecycle-and-recovery`). The repaired fences hold on their primary paths but miss adjacent interleavings: consumed-checkpoint recovery can drive a session under human control, approval edits persist unredacted checkpoint data, a dual-child suspension batch loses one continuation, a sibling history failure publishes an unusable parent suspension, recovery can admit after shutdown drained, nested resume double-counts restored child cost in ancestor rows, and preempted recovery reports success after store errors. Full evidence: [review-2027-01-01-grill6-findings.md](../../../docs/design/review-2027-01-01-grill6-findings.md), core-1..core-7.

Findings owned here: `core-1`, `core-2`, `core-3`, `core-4`, `core-5`, `core-6`, `core-7`. All `[new]`; no backlog rows promoted.

## What Changes

- `core/recover.go`, `core/session_takeover.go`: gate consumed-checkpoint recovery on the session control state and lease admission (core-1); fence recovery admission against shutdown across the gate wait and token consumption (core-5).
- `core/resume.go`: redact edited approval arguments in both checkpoint representations before `UpdatePending` (core-2).
- `core/runtime/runtime_schedule.go`, `core/runtime/runtime_batch.go`, `core/drive_turn.go`, `core/drive_lifecycle.go`: settle every suspending child in a batch, never persist a parked child as `not_executed` (core-3); surface sibling history append failures instead of saving an incomplete parent suspension (core-4).
- `core/chains/limits.go`: subtract the restored child cost seed from cost lineage as token lineage already does (core-6).
- `core/recover_preempted.go`: distinguish store errors from absence/contention in `PendingInput`, `SuspensionToken`, and `ConsumeIf` (core-7).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Every fix enforces an existing normative contract; `skip_specs: true`. New scenario IDs witness existing requirements.

## Impact

- Affected specs: none (witness registration only).
- Affected code: `core/` root, `core/runtime/`, `core/chains/`. `core/stores/` is read-only here (owned by `repair-storage-and-postgres-qualification`). `core/definition_options.go` is read-only here (owned by `repair-declarative-replay`).
- Shared surfaces: `openspec/scenarios.json`, `docs/design/types.md`, `CHANGELOG.md` through the integration writer.
