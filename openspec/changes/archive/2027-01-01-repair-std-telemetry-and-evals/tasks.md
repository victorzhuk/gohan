# Tasks

## 1. Decision record

- [x] 1.1 Write `docs/adr/0255-telemetry-spool-and-evals-contracts.md` defining spool callback re-entrancy and lock ordering, `SignalEval` redaction, and lazy `Online.Evaluate` calibration policy. Verify numbering follows `0254`.

## 2. Telemetry spool durability, deadlock, and erasure

- [x] 2.1 Update `std/telemetry/spool.go` to open segments with `O_APPEND` / seek on `rollback`, truncate unconditionally on partial write errors, commit/fsync before rolling segments, bounds-check `bodyLen` before allocation in `scanSegment`, and set `st.next = maxSegNumber + 1` in `recoverStream`. Add unit tests for `telemetry.spool-rollback-safe` and `telemetry.spool-bounds-body-len`.
- [x] 2.2 Update `std/telemetry/spool_erasure.go`, `spool.go`, and `spool_delivery.go` to enforce `s.mu -> dd.mu -> st.mu` lock order, move caller redaction/diagnostics/fsync outside `s.mu` per ADR-0255, serialize `EraseSubjects` + filter `Append`, match `rec.Eval.{SessionID,RunID}`, pass removed IDs to `clearErasureState`, compact acked on-disk erased records, make repeated `Shutdown` idempotent while closing `st.f`, and synchronize `RemoveDestination`. Add race tests for `telemetry.spool-no-deadlock-erasure` and `telemetry.spool-erasure-complete`.
- [x] 2.3 Update `std/telemetry/{export,metrics,convention}.go` to count `d.inflight` in `UnresolvedWork`, enforce `MaxInstruments` in `reserve`, redact `rec.Eval.Results[].Reason`, drop unregistered metrics in `Metrics.Gauge`, and fail closed on unknown `ContentMapping`. Bind `telemetry.eval-reason-redacted-before-export` to the exporter payload. Bind `telemetry.export-unresolved-includes-inflight` to a blocked exporter. Verify group 2 with `timeout 3m go test -timeout 3m -race -p 2 ./std/telemetry/...`.

## 3. Online and offline evaluations

- [x] 3.1 Update `std/evals/online.go` to attach `types.WithRunInfo(jobCtx, job.info)` in `Online.run` (`release.online-eval-redaction-identity`), track active in-flight count separately from per-window `Rates.Unknown` (`release.online-window-roll-unknown-safe`), broaden `parseScore` and track sync `Ingest` failures + export goroutines, and enforce lazy `Evaluate` calibration policy per ADR-0255 (updating `score_test.go` if needed).
- [x] 3.2 Update `std/evals/calibration.go` (`mae > max+1e-9` + `NaN` refusal; `release.calibration-exact-boundary`), `std/evals/shadow.go` (`Done` on error-free sides + `ctx.Err()` check), `std/evals/release_checks.go` (`NaN` -> fail closed in `Gate.Decide`), and `std/evals/evaluators.go` (non-empty `keywords` in `supported`, `ToolUse.Args` scan in `safetyEval`). Verify with `timeout 3m go test -timeout 3m -race -p 2 ./std/evals/...`.

## 4. Integration check

- [x] 4.1 Register new scenario IDs in `openspec/scenarios.json`, remove the consumed spool-lock row from `docs/backlog.md` upon archive, and run `just lint`, `just spec`, and `timeout 3m go test -timeout 3m -short -race -p 2 -parallel 2 ./std/telemetry/... ./std/evals/...`.

Apply the [shared acceptance checks](../../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
