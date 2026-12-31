# Proposal

## Why

Baseline `4356bc5` has 24 durability, concurrency, recovery, and budget-accounting defects inside `core/` and `core/runtime/`. A full `streamHandoff` buffer defeats `StallGuard` by blocking on `q.space.Wait()`; caller cancellation loses settled shielded tool results and terminal writes; native preemption can drop completed model tool calls; child suspensions in multi-call batches discard settled siblings; recovery resets live-run budgets, double-charges pending calls, panics on nil `Checkpoints`, swallows `ByID` errors, reapplies settled resume decisions, and races concurrent sweeps sharing `WithRecoveryRuntime`; resumed children stop charging parent `MaxCost`; `ShareFixed` is unenforced under unbounded parents; `MaxToolCalls` permits an extra model turn; `ControlWait` becomes `HumanApproval`; remote `AttachStream` can poll forever; preparation failure leaks shutdown entries; repeated `Shutdown` returns `nil` early; detached credential resolution lacks a deadline/heartbeat; recipe redirects skip per-attempt middleware; `Maintain` eviction retry state is in-memory only; `Explain` exposes live config slices; and `Stack.Close` retains health probes.

Findings owned here: `core5-4`, `core5-5`, `core5-6`, `core5-7`, `core5-11`, `core5-12`, `core5-13`, `core5-14`, `core5-18`, `core5-19`, `core5-20`, `core5-21`, `core5-22`, `core5-23`, `core5-24`, `core5-25`, `core5-26`, `core5-27`, `core5-28`, `core5-29`, `core5-30`, `core5-32`, `core5-33`, `core5-34` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- Stall, cancellation, terminal reason, and control-wait fidelity (`core/stream_stall.go`, `core/stream_lifetime.go`, `core/drive_turn.go`, `core/drive_lifecycle.go`, `core/lifecycle_terminal.go`, `core/native_conversation.go`, `core/runtime/runtime_batch.go`):
  - Switch `streamHandoff` to durable-only delivery and wake `q.space.Wait()` when `StallGuard` fires.
  - Use a bounded `context.WithoutCancel` completion context for appending settled shielded tool results and writing terminal `Finish`/event records.
  - Preserve `StopCancelled` from `finishTurn` rather than overwriting it with runtime `StopLimit`.
  - Preserve `ControlWait` verdict and `WakeAt` deadline through native batch scheduling.
- Preemption, multi-call child suspension, and recovery safety (`core/drive_turn.go`, `core/runtime/native.go`, `core/preemption.go`, `core/resume.go`, `core/recover.go`, `core/recover_preempted.go`, `core/build_options.go`):
  - Serialize pending tool batch state before advancing native phase to `batch`.
  - Persist already-settled sibling results in multi-call batches when a child subflow suspends and bind `Checkpoint.Child` to the exact suspended call slot.
  - Guard nil `Checkpoints` in `Recover`, propagate `Runs.ByID` errors in `Stack.runByID`, detect already-persisted resume settlements on replay, and isolate/serialize `WithRecoveryRuntime` across concurrent sweeps.
- Budgets, subflow caps, and recipe redirects (`core/chains/limits.go`, `core/flow_tool.go`, `core/drive_turn.go`, `core/native_effects.go`, `core/lifecycle_suspend.go`, `core/recover.go`, `core/recipe_flow.go`, `core/native_flow.go`, `core/deprecated.go`):
  - Persist run-scoped turn, cost, token, and admitted tool-call identity progress at recoverable effect boundaries via optional `RunProgressRecorder` / `RunSpendRecorder` (ADR-0254).
  - Share the parent cost tree in `LimitsState.ResumeBranch` and persist tree spend on suspension/settlement.
  - Stop with `StopLimit` when the final `MaxToolCalls` batch settles without starting another model turn.
  - Enforce `ShareFixed` before recording child completion even when parent `MaxCost == 0`.
  - Route recipe deprecation redirects through the applicable per-attempt governance middleware while retaining one settlement at successor pricing.
- Tracking, attach, detached prep, shutdown, retention retry, and Explain (`core/conversation.go`, `core/conversation_steer.go`, `core/conversation_stream.go`, `core/stream_lifetime.go`, `core/shutdown.go`, `core/health.go`, `core/stack_maintain.go`, `core/explain.go`, `core/native_preview.go`):
  - Prefer authoritative `SessionRunFinder` for `Cancel`/`Steer` and tie local tracking to worker completion.
  - Refresh durable run state on remote `AttachStream` after empty catch-up and surface missing terminal records explicitly.
  - Drop shutdown tracking on preparation failure, share completion/result across repeated `Shutdown` calls, and drop registered health probes on `Stack.Close`.
  - Move detached credential resolution onto the bounded worker context with lease heartbeat.
  - Persist pending run-eviction IDs durably via an optional discovery/completer surface (ADR-0254) so `Stack.Maintain` retries survive restarts.
  - Clone mutable `Explain` preview inputs and detach returned samples from stack-owned slices.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `runtime`: durable-only switch on consumer stall, bounded completion writes on cancel, preemption batch preservation, `ControlWait` fidelity, `StopCancelled` preservation, and shared `Shutdown` completion.
- `recovery`: nil `Checkpoints` guard, `ByID` error propagation, idempotent already-settled resume replay, isolated concurrent recovery runtimes, and durable run-progress restoration.
- `limits`: run-scoped progress persistence, `MaxToolCalls` stop-after-final-batch, and `ResumeBranch` shared cost tree.
- `streams`: remote `AttachStream` row refresh and explicit missing-terminal reporting, plus bounded detached credential resolution.
- `subflows`: multi-call batch sibling preservation on child suspension and `ShareFixed` enforcement when parent `MaxCost == 0`.
- `stores`: optional `RunProgressRecorder` and durable run-eviction retry discovery interfaces (preserving frozen `Runs` and `SessionLog` method sets).

## Impact

- Reserves **ADR-0254**.
- Serializes after `repair-permission-authority-and-erasure` on `core/conversation.go`, `core/resume.go`, `core/stream_lifetime.go`, and `core/recover.go`.
- Optional store interfaces stay additive; stores without them keep documented fallback behavior.
- Fixes the weak test assertions identified in `core/native_stall_test.go:97,166`, `core/native_recovery_contract_test.go:223`, and `core/stack_maintain_test.go:823`.
