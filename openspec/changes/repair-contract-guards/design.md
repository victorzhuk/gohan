# Design

## Tool contracts

Track `WithEffect` option presence separately from the effect value. `types.ReadOnly` is zero. Omission returns `fmt.Errorf("gohan: tool %q declares no effect; pass WithEffect", name)`. Preserve effect-derived risk and explicit `WithRisk` behavior in both option orders. Migrate direct and factory-created tools to explicit effects. In `outBlocks`, refuse only `types.ToolResult` with non-nil `Error` and `Outcome == types.Succeeded`. Preserve `Failed` with an error and all other valid pass-through results.

## Conversation seams

Trust `RunForSession` for liveness. The local-map path still requires the returned `RunID` to match. Keep the `ByID` and `RunActive` fallback for stores without the finder. Direct `Resume` requires `CheckpointResumer` on checkpoints and `CheckpointRuns` on runs. It does not require `ResumeReadyLister` on checkpoints. Recovery retains listing and conditional consumption. ADR-0219 supersedes only the direct-resume listing clause of ADR-0145.

This packet owns both graph constructor changes and principal admission. Remove the unused stack argument from `einoflow.FromRunnable[In, Out](r compose.Runnable[In, Out])` and `adkflow.FromWorkflow[In, Out](wf *workflow.Workflow)`. Both return `gohan.Flow[In, Out]`. Require a principal at `Invoke` before driving either graph. Preserve nil-input constructor guards. Migrate all calls in `adapter/eino/einoflow/graph_test.go`, `adapter/eino/einoflow/resume_test.go` and `adapter/adkgo/adkflow/graph_test.go`. Update both packages' `doc.go` files and the examples in `docs/design/scenarios.md`, including the nonexistent `FromAgent` reference and the incorrect two-result assignment. Replace the stale constructor entries in the flow Contract table. Each adapter must construct and invoke a real graph successfully with a principal and deny an invocation without a principal before any node executes.

## Store contracts

Add `SessionLeaseProbe interface { SessionLease(ctx context.Context, sessionID string) (bool, error) }` in `core/stores/session.go`. Implement it on memory and PostgreSQL runs. PostgreSQL maps only no rows to `(false, nil)` and propagates database and cancellation errors. Prefer the probe where lease inspection controls progress. If it fails, propagate the error and do not try `SessionLeaseActive`. Keep the bool-only interface for existing implementers.

`Cancel` signals once before polling. Propagate a probe failure from the wait instead of reporting lease release. Preserve shadow behavior and the lease deadline. Caller cancellation while waiting still ends the wait without an inspection error. A cancellation error returned by the probe is an inspection error and must propagate. `TakeOver` also calls the wait after signaling and updating control. Propagate inspection errors there without implying those earlier effects were undone. Do not re-signal on a failed poll. Existing bool-only stores cannot distinguish failed inspection from an absent lease.

Migrate `cancelProbeRuns` in `core/conversation_cancel_shadow_test.go` to intercept the new probe. Its embedded `MemoryRuns` would otherwise promote the new method and bypass `SessionLeaseActive` instrumentation. Use a separate fixture that implements only the legacy bool interface to prove compatibility.

A store that exposes neither lease reader still does not poll after a signal. Exercise this distinct non-polling path through `Cancel` and `TakeOver`.

Apply error-aware inspection to the memory session log's delete, fork and workspace-cleanup claim, and to memory erasure. Apply it to PostgreSQL session deletion, purge and erasure. Refuse the operation on inspection error. Keep legacy bool-only behavior for implementations without the new probe.

The `Run` Contract block lacks `RootRunID`, `ParentRunID`, `Depth` and `NoticeEndpoint`. Add those fields from `core/stores/runs.go`. The `SessionMeta` fields match `core/stores/session.go`, so do not change that block. Document finder and probe precedence in `docs/design/compatibility.md`.

## Stream capacity

`Build` rejects a negative `WithStreamBuffer` value. Preserve zero, omitted and positive behavior. This rule does not change direct `NewStreamBuffer` behavior.

## Verification

Use targeted package tests for each witness in `tasks.md`. Run the PostgreSQL probe tests with a working database and the full-tag lane. The new PostgreSQL failure witness is a future application prerequisite, not evidence from this planning edit. Validate scenario ownership and the affected contracts during application.
