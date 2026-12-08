# Proposal

## Why

Four confirmed defects weaken telemetry and online evaluation. The chat span opened for a model call never ends on three early-return paths, so span trees leak. The run-identity telemetry decorator hides the optional gauge surface, so bulkhead occupancy gauges are dropped for every run. Online evaluation settlement exports records with a background context, so a stuck record sink blocks worker exit and shutdown never returns despite its deadline. The judge score parser reads list numbering as the score.

## What Changes

- The chat span ends exactly once on every model-call exit path, including journal reserve failure, completed-step replay and pre-call reconciliation refusal.
- The run-identity telemetry decorator forwards gauge observations when the wrapped sink implements the gauge surface; it drops them silently otherwise, matching the existing decoration contract.
- Online evaluation settlement exports under the shutdown context, never a background context, so a blocked sink cannot extend shutdown past its deadline; unacknowledged records are reported unresolved and a noncooperating sink cannot claim delivery.
- Judge output parsing reads the score the rubric requests on its inclusive 0..1 scale and never mistakes list numbering for the score; a missing score is an unscored result, not a zero.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `telemetry`: chat span lifecycle is closed on every exit path, and decorated telemetry forwards gauges.
- `release`: online evaluation shutdown is bounded by its context, and judge score parsing ignores list numbering.

## Impact

No port changes: the gauge surface is the existing optional interface, and decorators may grow. No stored shapes change. Existing telemetry and release scenarios keep their IDs and must stay green; the new scenarios pin the repaired semantics.
