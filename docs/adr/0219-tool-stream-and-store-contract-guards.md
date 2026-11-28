# ADR-0219: Tool, stream and store contract guards

Date: 2026-11-28
Status: Accepted (repair-contract-guards)
Supersedes: the direct-resume `ResumeReadyLister` clause of ADR-0145 (§2)

## Context

Several shipped contracts admitted a weaker path than their purpose required. `NewTool` defaulted an omitted effect to `ReadOnly` instead of refusing it, and an errored `Succeeded` result could pass through as success. Direct `Resume` asserted a ready-listing capability it never used. Lease inspection was bool-only, so a store failure was indistinguishable from an absent lease in cancellation, takeover and session maintenance. Both graph constructors carried an unused stack argument and admitted an unauthenticated invocation. `Build` accepted a negative stream buffer.

## Decision

- **Explicit tool effect.** `NewTool` tracks `WithEffect` presence separately from the zero-valued `ReadOnly`. Omission fails construction with an error naming the tool. Effect-derived risk and explicit `WithRisk` remain effective in either option order. Direct and factory-created tools migrate to explicit effects.
- **Valid results only.** The tool output step refuses a `ToolResult` with `Outcome == Succeeded` and a non-nil `Error`. `Failed` with an error and every other valid result pass through unchanged.
- **Store-clock liveness.** `ActiveRun` trusts `RunForSession` when the store exposes it. A locally held candidate is accepted only when its run id matches the returned run. A store without the finder keeps the `ByID` and `RunActive` fallback.
- **Token operations only.** Direct `Resume` requires `CheckpointResumer` on checkpoints and `CheckpointRuns` on runs. It does not require `ResumeReadyLister`. Recovery retains ready-checkpoint listing and conditional consumption. This supersedes only ADR-0145's direct-resume listing clause; its conditional-consumption, generation-fencing and recovery decisions stand.
- **Graph constructors.** `einoflow.FromRunnable[In, Out](compose.Runnable[In, Out])` and `adkflow.FromWorkflow[In, Out](*workflow.Workflow)` return `gohan.Flow[In, Out]` and take no stack. `Invoke` requires a principal and refuses with `ErrNoPrincipal` before any node executes. Nil-input constructor guards are unchanged.
- **Error-aware lease inspection.** `stores.SessionLeaseProbe` adds `SessionLease(ctx, sessionID) (bool, error)` as an optional `Runs` surface. Memory and PostgreSQL runs implement it; PostgreSQL returns `(false, nil)` only for no matching row and propagates database and cancellation errors. Where inspection controls progress — `Cancel`, `TakeOver`, session delete, fork, erasure and the workspace-cleanup claim — a probe error propagates and the operation refuses. Core never falls back to the bool-only reader after a failed probe.
- **Cancellation and takeover waits.** `Cancel` and `TakeOver` signal once, then wait only when a lease reader exists. Lease release, the deadline or caller cancellation ends the wait. A probe error propagates without a second signal or an implied undo of earlier effects. A cancellation error returned by the probe is an inspection error, distinct from caller cancellation. Shadow cancellation keeps its no-wait behavior, and a store with neither reader does not poll.
- **Stream capacity.** `Build` rejects a negative `WithStreamBuffer`. Omitted, zero and positive values keep their behavior, and direct `NewStreamBuffer` is unchanged.
- **Run contract block.** The `stores` Contract records the run-tree fields the shipped `Run` already carries: `RootRunID`, `ParentRunID`, `Depth` and `NoticeEndpoint`. `SessionMeta` is unchanged.

The `Runs` and `Checkpoints` port method sets do not grow. Callers discover `SessionLeaseProbe` by type assertion. The `stores` and `flow` specs define the fallback when the probe is absent.

## Consequences

- An omitted `WithEffect` is a construction error rather than a silent read-only tool; explicit effects and negative stream capacity are v0 behavior changes.
- Direct resume works against token-capable stores that cannot list ready checkpoints; recovery still requires listing.
- Graph callers drop the stack argument, and an invocation without a principal fails before execution.
- A store that cannot inspect a lease refuses progress instead of reporting an absent lease. Existing bool-only stores keep their behavior where the probe is absent.
- The tools, flow, stores, suspension and streams specs move to their next versions. `docs/design/types.md` is regenerated because the optional interface and the corrected constructor signatures are normative.
