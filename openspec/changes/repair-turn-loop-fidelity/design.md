# Design

## Decisions

1. **Represent governed errors consistently.** An ordinary execution error produces a `Failed` result with its existing permanent error and `not_executed:` prefix. End the span after the result is known. Cancellation and control errors retain their current propagation and still end the span.

2. **Keep both errors without granting a retry.** Join the provider error and the partial-append error. `errors.As` must find the model error and `errors.Is` must find the storage cause. A joined persistence failure does not authorize retry, failover, or a successful terminal result. Inspect boundary classifiers and change them where needed so the durable-write failure is not masked. Controlled cancellation continues to append nothing.

3. **Test the production loop.** Delete `driveTurns` and helpers used only by it. Inventory all call sites and scenario IDs before deletion, including indirect helpers. Rebind tests to the native effect pair driven by `DriveLifecycle`, with valid limits. Preserve every behavior assertion and scenario witness. If the old loop asserted a divergence, replace it with a production-path assertion that preserves the underlying contract. Document any removed assertion and its equivalent witness in the change record.

4. **Persist retry progress with unambiguous provenance.** Append the truncation result or repair assistant and prompt before another model call. Restore the attempt counts and any retry allowance from durable, run-scoped state after a crash. Ordinary history text alone is not proof of an attempt. Choose a durable representation compatible with the existing envelope and checkpoint rules. Define behavior for older records and reject unsupported future data rather than inventing progress. Update `HistoryVersion` and the in-memory history only after successful persistence.

5. **Respect append and replay invariants.** Preserve existing tool-call ordering, pending-call reconstruction and idempotency. A crash before or after the append must not duplicate messages or execute a truncated call. Cover both stale-running and resumed-checkpoint paths. Account for retry-specific writes explicitly in `Explain` and the recovery contract instead of claiming they are non-read-only tool batches.

6. **Coordinate ownership.** This change owns retry-turn persistence and its write-accounting delta. `repair-native-recovery` owns backend selection, decision routing, sweep handling and shadow cancellation. Use a distinct ADR identifier and coordinate shared source edits.

## Verification

- Exercise an ordinary governed failure through the production lifecycle. Check history, journal, event and span. Separately check cancellation and control errors.
- Inject a provider error and an append error together. Check both causes and confirm no retry or terminal success masks the failed write.
- Inventory and rebind every dead-loop test and scenario. Compare assertions and execute named witnesses through production. Give each native fixture valid limits.
- Crash on both sides of each retry append. Resume and recover with prior attempts, retry allowance and history intact. Check no duplicate append, execution or reset budget. Cover legacy and unsupported records.
- Run the required closure gates in tasks.
