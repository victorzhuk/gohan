# Repair runtime adapter fidelity

## Why

AG-UI omits the stop reason and ignores a typed terminal error while it waits for a run row. Detached run pumps must not block after a caller stops waiting. Eino's orchestration view is lossy, but the default provider request uses the original working history.

## What Changes

- Cover the actual Eino model request with history fidelity regressions.
- Add the stop reason to AG-UI finished events.
- Preserve adapter-specific run-record polling and detached delivery behavior.
- Share terminal mapping only within AG-UI while preserving transport boundaries.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `messages`: eino history fidelity.
- `agui`: terminal stop reason.

## Impact

ADR-0216 records the adapter boundaries. Integrate after `repair-identity-seams` and `repair-run-integrity`. Preserve the exported bridge codecs.
