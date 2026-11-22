# ADR-0210: Turn-loop fidelity and retry durability

Date: 2026-11-22
Status: Accepted (repair-turn-loop-fidelity)

## Context

Governed execution errors could appear as successful results. A failed partial-turn append could replace the provider error. Retry turns and their attempt budgets existed only in memory. Turn-loop tests exercised `driveTurns`, a loop without a production caller.

## Decision

- **Failure outcomes.** An ordinary governed execution error produces a `Failed` result with a permanent `not_executed:` error. History, journal, event and tool span report the same outcome. Cancellation and control errors retain their existing propagation and span behavior.
- **Both failures remain visible.** A provider error and a failed partial-turn append are joined. The model error remains discoverable with `errors.As` and the append cause with `errors.Is`. The failed append does not authorize retry, failover or terminal success. Controlled cancellation does not append a partial turn.
- **One production lifecycle.** Delete `driveTurns` and bind turn-loop tests to the production lifecycle. The production lifecycle drains signals at safe points and executes an empty batch step between model turns. Rebinding preserves every behavioral assertion and scenario witness. Three dead-loop-only shapes were replaced by production-path assertions of the same contract: the configured base output allowance is seeded by the retry restore before the first request, so it reaches the request on the direct-drive path as it did under the deleted loop; cancellation between steps stops before a not-yet-started batch, while the cancel shield is witnessed for an in-flight effect; component events reach the iterator through the lifecycle relay, child-wrapped when a run identity is present, so transport-only event counts became shape assertions over the same events.
- **Durable retry progress.** Append each truncation retry or structured-output repair turn before the next model call. Store run-scoped attempt counts and token allowance in the retry message metadata and the driver backend record. The append precedes the backend write, so restore prefers the newest matching run-scoped retry message and falls back to the backend record only when the loaded history carries none; a stale backend record can never regress the counters. Do not append the same run and turn twice. A re-issued response for an already persisted retry turn is discarded.
- **Write ordering.** Append the retry turn first, advance the history version only on success, then write the backend record and update in-memory messages and counters. A failed append advances no retry progress. Batch backend rewrites preserve retry progress. A positive restored token allowance replaces the configured next-request allowance; zero leaves it unchanged.
- **Journal finish fidelity.** A completed model journal entry carries its finish reason. Replay re-applies a granted truncation or repair decision instead of parking the recorded calls, so a run that crashed between the journal completion and the retry append cannot execute a truncated call. An entry without a finish reason is a legacy record and replays without a retry decision.
- **Version compatibility.** New native progress records use version 2. Version 1 remains readable without retry progress. Version 1 records carrying retry progress, future versions and negative counters are incompatible.
- **Persistence projection.** `Explain` identifies the retry-specific append separately from ordinary tool-batch write counts.

## Consequences

- Persisted governed failures agree with their public and telemetry outcomes. Existing records are not rewritten.
- A storage failure remains visible alongside the provider failure and cannot become successful completion.
- Recovery retains bounded retry attempts and allowance without inferring progress from arbitrary history.
- Retry decisions stay caller-supplied driver hooks. This change owns their durable semantics when bound; binding them from a resolved flow policy is a separate admission because no policy surface exists today. A flow that binds neither hook never earns a retry turn.
- Production lifecycle coverage includes its safe-point and batch boundaries without weakening the existing contracts.
- The cancel-shield contract is witnessed in two layers: `std` proves the middleware keeps an in-flight tool context alive and lets it settle, and the rebound native test proves the lifecycle waits for that effect before returning. No single fixture wires the production middleware through the native driver because the in-package core test cannot import `std` without a cycle; an external-package integration witness is a separate test-infrastructure admission.

## References

- `openspec/specs/tools/spec.md` - governed execution outcomes.
- `openspec/specs/runtime/spec.md` - lifecycle, error fidelity and durable retry turns.
- `openspec/specs/recovery/spec.md` - retry persistence accounting.
- [ADR-0208](0208-recovery-backend-selection-and-chained-decisions.md) - recovery backend selection.
