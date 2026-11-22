# Proposal

## Why

The production turn loop misreports failures, drops an error class, keeps a dead twin that tests exercise instead of it, and loses retry turns on crash — all in `core/drive_turn.go`, verified at `54abbdb5`:

- A governed exec error renders as `Outcome: Succeeded`. `governedAskExec` builds the failure literal with `ID` and `Error` only (`core/drive_turn.go:1392-1395`), and `Succeeded` is the zero value of `types.Outcome` (`core/types/message.go:190`). History, the journal entry, `ToolFinished`, the durable batch record and shadow replay all record a permanently failed call as `Succeeded` with a `Permanent` error attached. Every other synthesis site sets `Outcome: types.Failed` (`core/drive_turn.go:1036-1037,1294-1299`, `core/runtime/runtime_batch.go:99`, `core/foreign_conversation.go:282`).
- A mid-stream provider failure loses its class when the partial-append also fails: `if aerr := appendFailedPartial(...); aerr != nil { err = aerr }` (`core/drive_turn.go:563-565`) overwrites the provider error, so `types.ModelError` classification (overflow, retry, failover) never reaches the boundary callers branch on.
- `driveTurns` (`core/drive_turn.go:264`) has no production caller. Production drives `modelEffect`/`batchEffect` as runtime effects through `Lifecycle.drive`; `driveTurns` is called only from eight test files (`drive_turn_test.go`, `compaction_stage_test.go`, `stream_previews_test.go`, `telemetry_test.go`, `max_turns_metric_test.go`, `calibration_test.go`, `stream_reasoning_test.go`, `compaction_forbidden_test.go`). Behavior changes in the real loop — terminal handling, `MaxTurns` accounting, steer drain — pass tests that exercise the other loop.
- The truncation retry turn (`core/drive_turn.go:650`) and the structured-output repair turn append to `env.msgs` only; unlike the final assistant message and `appendFailedPartial`, they never go through `HistoryAppender`. A crash between retry turns recovers without the truncation result and resets the `truncated`/`repaired` attempt accounting, so a bounded-repair budget does not survive a crash.

## What Changes

- Set `Outcome: Failed` for an ordinary governed execution error. Make the tool span, history, journal and event agree. Preserve cancellation and control-error handling.
- Join a provider failure with a failed partial-history append. Preserve both causes without treating a failed persistence operation as successful.
- Delete the production-dead `driveTurns` loop. Rebind its tests to the production lifecycle and preserve their assertions and scenario coverage.
- Persist truncation and structured-output repair turns before the next model call. Restore retry accounting across recovery without treating arbitrary user history as retry state.
- Record the decisions in an ADR. Register and bind the scenarios in this change.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tools`: governed execution failure outcomes.
- `runtime`: provider and persistence errors, retry durability and production-loop coverage.
- `recovery`: persistence accounting for retry turns.

## Impact

The native turn driver, replay, test fixtures, scenario registry, persistence projection, documentation and changelog change. A newly recorded governed failure changes from `Succeeded` with an error to `Failed` with an error. Existing persisted records are not rewritten.

Coordinate with `repair-native-run-limits`: native builds without configured limits may be refused. Give every affected lifecycle fixture valid resolved limits. `repair-native-recovery` owns backend selection and consumed-decision routing, not retry-turn semantics.
