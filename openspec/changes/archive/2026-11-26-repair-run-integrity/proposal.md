# Repair run integrity across suspension and recovery

## Why

Foreign checkpoints omit backend versions, forcing replay or refusal even on the same version. Fresh foreign runs omit ledger totals. Native constructors accept foreign registrations. The suspension path swallows encode errors, abandonment skips stop-reason recording, and child heartbeat and ask-persistence failures lack context. Compaction publications repeat before every provider call. An opaque child can silently inherit `ReadOnly`.

## What Changes

- Persist backend versions during suspension. Unwrap both private runtime layers and validate backend bytes against the pinned effective runtime before token consumption. Preserve version-only comparison for external runtimes without a decoder.
- Bind the fresh foreign ledger to the lifecycle in `core/stream_lifetime.go`.
- Reject foreign registrations in both constructors in `core/native_conversation.go`.
- Treat suspended-batch encoding failures as terminal failures at every suspension dispatcher. Retain both diagnostic causes without exposing an actionable suspension. Encode final taints once in `core/drive_turn.go`.
- Record child lease heartbeat failures with the child run and session identity in `core/flow_tool.go`.
- Reuse terminal finish narrowing for `abandonRun` in `core/recover.go` and `core/lifecycle_terminal.go`.
- Add context to `persistAskResult` append errors in `core/drive_turn.go`.
- Memoize successful publication reconciliation by validated payload in `core/compaction_stage.go` and its native and foreign callers.
- Require `WithChildEffect` for opaque or unregistered `FlowAsTool` children in `core/flow_tool.go`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `runtime`: backend resume strategy contract, suspended batches and foreign accounting.
- `recovery`: abandoned-run stop reason.
- `subflows`: effect-derivation contract and child lease errors.
- `flow`: native constructor admission.
- `context`: publication reconciliation.

## Impact

Native and foreign run paths and their test fixtures change. Empty versions remain equal. A legacy empty checkpoint resumed by a versioned foreign runtime takes the agent replay or graph refusal path. Previously accepted foreign names and undeclared opaque children are refused. ADR-0214 records the decisions.

The `simplify-core-structure` handoff includes `core/drive_turn.go`, `core/stream_lifetime.go`, `core/foreign_conversation.go`, `core/native_conversation.go` and `core/recover.go`. It preserves this packet's behavior witnesses after refactoring.
