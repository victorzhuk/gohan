# Simplify core structure without changing behavior

## Why

The driver repeats history transitions and recovery paths. Preview accumulation also repeats string concatenation.

## What Changes

- Share history append handling while adopting the version returned by the store.
- Simplify native preparation and recovery paths without changing their ordering or outcomes.
- Accumulate preview deltas without changing emitted events.
- Remove the package-only resume-validation file and retain its test.
- Retain memory history messages used by session forks.
- Preserve stream-buffer behavior. The contract-guards packet owns negative buffer validation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Preserve supported driver and store behavior.

## Impact

Internal refactor after run integrity, identity seams and runtime adapter fidelity. No spec delta or ADR.
