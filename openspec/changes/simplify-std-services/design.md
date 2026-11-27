# Design

## Telemetry admission

`Pipeline.admit` and `Spool.admitOne` apply matching content and redaction rules. Share only pure admission and redaction logic with equivalent inputs and results. Preserve each owner's diagnostics, public options and forbidden-dimension handling.

## Telemetry delivery

Keep outcome decoding and queue drops and retries in `Pipeline`. Keep WAL parking, cursor ordering, draining and close transitions in `Spool`. Do not merge their state machines.

Preserve each filesystem operation's existing write, sync and rename order. Preserve crash recovery and post-rename error handling. Do not impose a universal fsync sequence.

## Recipes and evals

Preserve recipe error timing at invocation. Do not introduce a shared deferred-error wrapper without a demonstrated common contract.

In `Online.Evaluate`, extract only a predicate called under the existing lock. Keep capacity, budget, `Unknown`, worker reservation, `wg.Add` and enqueue under that lock. Launch the reserved worker after unlock. Do not separate the capacity check from enqueue.

## Verification

Run targeted telemetry, flow and evals tests and race checks for changed concurrent paths. Preserve existing scenario bindings and add ordinary regression witnesses for full queue, cancellation and concurrent close. This packet registers no scenarios.
