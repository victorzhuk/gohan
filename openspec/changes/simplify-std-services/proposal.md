# Simplify standard services without changing behavior

## Why

Telemetry pipeline and spool repeat attribute admission and redaction. Online evaluation keeps admission and dispatch under one lock.

## What Changes

- Share equivalent pure attribute admission and redaction logic in telemetry.
- Keep pipeline queue and spool WAL delivery, lifecycle and durability transitions at their existing owners.
- Extract only a locked admission predicate for online evaluation.
- Preserve recipe error timing at invocation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Keep existing behavior and test contracts.

## Impact

Internal `std` refactor after standard policy ownership. Preserve observable errors, admission, delivery and durability. No ADR or spec delta.
