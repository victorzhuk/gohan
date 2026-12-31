# Proposal

## Why

The durable telemetry spool (`std/telemetry/`) and online/offline evaluation packages (`std/evals/`) contain 3 critical and 11 high/medium/low defects at baseline `4356bc5`. Most critically: `Spool.writeRecords`/`rollback` can permanently corrupt segments on partial writes or rollbacks and resurrect pre-roll records; `Spool.compactErasure` has an AB-BA lock-ordering deadlock; `scanSegment` allocates an untrusted 32-bit `bodyLen` before bounds-checking (startup OOM); `Spool.EraseSubjects` leaves parked/expired IDs and acked erased records on disk; `Spool` holds `s.mu` across caller redaction/diagnostics/fsync (`backlog`); `Online` workers omit `RunInfo`, breaking `std/redact.Redactor` on every job; `rollWindowLocked` drives `Rates.Unknown` negative; and `calibration.go` inverts its tolerance check.

Findings owned here: `stdg5-4`, `stdg5-5`, `stdg5-6`, `stdg5-15`, `stdg5-16`, `stdg5-23`, `stdg5-24`, `stdg5-26`, `stdg5-27`, `stdg5-28`, `stdg5-34`, `stdg5-35`, `stdg5-40`, `stdg5-44` (`convention.go` side) (see [review-2026-12-28-grill5-findings.md](../../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes one row from `docs/backlog.md`: narrow the telemetry spool lock.

## What Changes

- `std/telemetry/spool.go`, `spool_erasure.go`, `spool_delivery.go`:
  - Fix segment write/rollback corruption (`O_APPEND` / `Seek(boundary)`, truncate unconditionally on write error, safe multi-segment commit boundary).
  - Fix AB-BA deadlock in `compactErasure` (single lock order `s.mu -> dd.mu -> st.mu`).
  - Bounds-check `bodyLen` (and max frame cap) before allocating in `scanSegment`.
  - Fix `EraseSubjects` parked/expired cleanup order, serialize concurrent erasures and filter active `Append`s, match `rec.Eval` fields, and compact segments containing acked erased records.
  - Fix repeated `Shutdown` unlocking closed lock fds and leaking segment fds, synchronize `RemoveDestination` on `s.dds`, and compute `st.next = maxSegNumber + 1` in `recoverStream`.
  - Narrow `s.mu` across caller redaction, diagnostics callbacks, and fsync with an explicit re-entrancy contract (ADR-0255, consumes backlog row).
- `std/telemetry/{export,metrics,convention}.go`:
  - Include `d.inflight` in `UnresolvedWork`, enforce `MaxInstruments` in `reserve`, and redact `rec.Eval.Results[].Reason` in `admitRecord`.
  - Return early in `Metrics.Gauge` on unregistered metrics; fail closed on unknown `ContentMapping`.
- `std/evals/`:
  - Attach `types.WithRunInfo(jobCtx, job.info)` in `Online.run`.
  - Separate live in-flight job count from per-window `Rates.Unknown` in `rollWindowLocked`.
  - Fix inverted tolerance `mae > max + 1e-9` and reject `NaN` in `calibration.go`.
  - Populate `Done` on error-free shadow sides and check `ctx.Err()` in `Shadow`; fail closed on `NaN` in `Gate.Decide`; require non-empty keywords in `supported` and scan `ToolUse.Args` in `safetyEval`.
  - Broaden `parseScore` (JSON, markdown, `key=val`, sentence-ending `0.`/`1.`, scale-range text), track sync `Ingest` errors and export goroutines, and specify calibration enforcement on lazy `Evaluate` (ADR-0255).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `telemetry`: spool callback re-entrancy and lock scope contract, crash-safe segment rollback/bounds/erasure, `SignalEval` redaction, and `MaxInstruments`/`UnresolvedWork` accounting.
- `release`: lazy `Online.Evaluate` calibration enforcement contract, `Shadow` `Done` evidence, and `NaN` gate refusal.

## Impact

- Reserves **ADR-0255**.
- Disjoint package ownership (`std/telemetry/`, `std/evals/`); runs in parallel with `repair-std-security-and-governance` and `repair-std-runtime-policies-and-recipes`.
- Consumes 1 row from `docs/backlog.md` upon archive.
