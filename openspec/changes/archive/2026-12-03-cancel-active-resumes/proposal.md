# Proposal

## Why

`Cancel` can find a live resumed run, but the mailbox rejects the signal while the run is `Resuming`. A caller cannot cancel that run before it finishes or suspends again.

## What Changes

- Accept `SignalCancel` for a run in `Running` or `Resuming`.
- Keep other signals restricted to `Running`. Keep the mailbox bound, lease checks and terminal-state refusals unchanged.
- Apply the same rule to the memory and PostgreSQL stores.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `stores`: admit cancellation while a run is resuming.

## Impact

The `Runs` interface and stored shapes stay unchanged. No migration is required. The shared store conformance test covers both active states.
