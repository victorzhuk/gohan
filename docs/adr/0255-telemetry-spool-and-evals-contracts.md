# ADR-0255: Preserve telemetry spool and eval contracts

Status: accepted

## Context

The `repair-std-telemetry-and-evals` change closes gaps at three boundaries: durable writes, export accounting, and release decisions. A failed append must not undo an earlier segment roll. Erasure must cover records that are already acknowledged. Eval window rolls must not hide work still in flight.

## Decision

1. **Keep one spool lock order.** Acquire `s.mu`, then `dd.mu`, then `st.mu`. If code holding an inner lock needs `s.mu`, snapshot the state and release the inner lock first. Run redaction, diagnostics, destination exports, and segment sync outside `s.mu`. These callbacks may call `Health()`. They must not call `Flush`, `Shutdown`, `EraseSubjects`, `RemoveDestination`, or `Append` on the same spool.
2. **Preserve the WAL across append failures.** Open segments with `O_APPEND`. Rollback seeks to the saved boundary and truncates unconditionally. When a batch crosses segments, fsync its written records before rolling. A later failure leaves those records on disk and in memory. Before allocating, recovery checks the frame body length against the remaining file size and a 64 MiB limit. The next segment number follows the highest recovered number.
3. **Filter appends during erasure.** Serialize erasures. Once the tombstone is durable, publish the active rule under `s.mu` and drop matching appends. Clear the active rule after successful compaction and tombstone removal. On failure, keep it active until the same erasure succeeds on retry or at the next open.
4. **Erase acknowledged data too.** Compact matching records even when their sequence is at or below the durable cursor. For `SignalEval`, match session and run erasure attributes against the corresponding eval identity fields. Clear parked and expired entries by the removed record IDs.
5. **Close spool files once.** The first `Shutdown` closes all open segment files and releases the spool lock. Repeated calls return the shared result. `RemoveDestination` guards the destination registry with `s.mu` and closes segment files before deleting the stream.
6. **Count unresolved exports and filter before export.** Count in-flight records if the drain does not finish. Refuse distinct instrument names beyond `MaxInstruments`. Redact each `SignalEval` result reason before export. An unknown `ContentMapping` drops content keys as `ContentNone` does. An unregistered gauge neither emits nor reports a diagnostic.
7. **Preserve online eval identity and live counts.** Attach each job's `RunInfo` before redaction. Count live jobs separately from per-window `Rates.Unknown` so rollover cannot make `Unknown` negative or disable overshoot protection. Count synchronous `Ingest` errors as unresolved, like asynchronous export failures.
8. **Apply one calibration gate.** Lazy `Evaluate` enforces the same gate as `Start` and returns the same error. Tests that exercise model judges past this gate activate them with explicit fixture approvals.
9. **Accept the calibration boundary, not `NaN`.** Calibration accepts `mae <= MaxClassError + 1e-9`, including zero error at a zero limit. Calibration and `Gate.Decide` fail closed on `NaN`.
10. **Distinguish shadow completion from cancellation.** Add `Done{Reason: StopCompleted}` to each error-free side before scoring. Return the context error when the shadow run is cancelled.
11. **Accept explicit scores, not list markers.** Parse score fields in JSON objects, Markdown bold or code, and `key=value` text. Accept sentence-ending `0.` and `1.` when they are scores, not list numbering.
12. **Require evidence in built-in evaluators.** `supported` requires at least one keyword. `safetyEval` checks tool arguments as well as the existing evidence fields.

## Consequences

- Callbacks can read spool health, but cannot re-enter spool mutation or draining.
- An acknowledgement does not exempt retained data from erasure.
- Lazy evaluation cannot bypass calibration. A missing numeric result cannot pass a release gate.
