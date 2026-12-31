# Design

## Context

`std/telemetry` owns durable local WAL spooling, erasure, and bounded export delivery; `std/evals` owns online evaluation, judge calibration, and shadow runs. Two items touch contract boundaries rather than pure bugs: defining callback re-entrancy before moving redaction/diagnostics outside `s.mu` (`docs/backlog.md`), and clarifying whether lazy `Online.Evaluate` must require calibration (currently `score_test.go` relies on unactivated `Evaluate`).

**ADR reservation:** `ADR-0255`.

## Decisions

- **Spool lock order & re-entrancy:** Enforce one strict lock order `s.mu -> dd.mu -> st.mu` across `spool.go`, `spool_delivery.go`, and `spool_erasure.go`. Perform caller `redactor.Redact`, `diag.Report`, and segment `Sync` outside `s.mu` where safe (or snapshot work under `s.mu`, release, invoke callbacks, and commit under lock), explicitly documenting that callbacks may call `Health()` but must not block waiting on `Flush`/`Shutdown` inside the same call stack.
- **WAL write & recovery invariants:** Open segments with `O_APPEND` (and call `Seek(boundary, io.SeekStart)` in `rollback`), always truncate to `boundary` on partial write error even if `st.size == boundary`, and commit/fsync before rolling segments so pre-roll records cannot be rolled back from memory while remaining synced on disk. In `scanSegment`, check `bodyLen < 0 || bodyLen > size-offset-spoolHeaderSize || bodyLen > maxFrameBytes` before allocating. In `recoverStream`, set `st.next = maxSegNumber + 1`.
- **Erasure completeness in spool:** Serialize `EraseSubjects`, match `rec.Eval.{SessionID,RunID}`, filter concurrent `Append` records while erasure is active, collect removed `RecordID`s inside `compactErasure` before calling `clearErasureState`, and force compaction when segments still contain `seq <= acked` data.
- **Spool shutdown & destination removal:** Return immediately on `already` in `Shutdown` before unlocking/closing `s.lock`, and close all open `st.f` segment files. Guard `s.dds` accesses in `RemoveDestination` with `s.mu` and close `st.f` before `os.RemoveAll`.
- **Export & metrics:** Add `d.inflight` to `unresolved` when `!d.drainDone`, track distinct `Instrument.Name` against `MaxInstruments` in `reserve`, redact `rec.Eval.Results[].Reason`, check `m.emit(name, attrs) == nil` in `Metrics.Gauge`, and fail closed on unknown `ContentMapping`.
- **Evals & calibration:** Attach `types.WithRunInfo(jobCtx, job.info)` in `Online.run`. Track active in-flight jobs separately from per-window `Rates.Unknown`. Fix `calibration.go` to `math.IsNaN(mae) || mae > max+1e-9`. Set `Done: types.Done{Reason: types.StopCompleted}` on error-free shadow sides, check `ctx.Err()` in `Shadow`, fail closed on `NaN` in `Gate.Decide`, require non-empty `keywords` in `supported`, and scan `ToolUse.Args` in `safetyEval`. Broaden `parseScore` and track sync `Ingest` errors + export goroutines. Document lazy `Evaluate` calibration requirement (or explicit uncalibrated test constructor) in ADR-0255.

## Verification

Run `timeout 3m go test -timeout 3m -race -p 2 -parallel 2 ./std/telemetry/... ./std/evals/...`, including deterministic tests for partial-write rollback, corrupt huge `bodyLen`, concurrent `EraseSubjects` + `Append` + `Flush` deadlock check, `Online` with real `std/redact.Redactor`, window rollover with in-flight jobs, and exact-boundary calibration (`MaxClassError: 0.0`). Run `just lint` and `just spec`.
