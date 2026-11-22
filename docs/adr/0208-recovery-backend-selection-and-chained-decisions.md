# ADR-0208: Recovery selects one backend and consumed chained decisions keep live resume semantics

Date: 2026-11-21
Status: Accepted (repair-native-recovery)

## Context

`Recover` requires a separately registered runtime even for a resolved native flow, and the recovered drive can replace that runtime after checkpoint decoding. A consumed child decision is applied to the parent instead of routed to the child. One candidate failure also stops the sweep, and local shadow cancellation can wait on the primary session lease.

## Decision

- **One backend per run.** An explicit `WithRecoveryRuntime` registration wins. Otherwise, a resolved native definition derives `runtime.NewNative()`. A foreign or unknown flow without an explicit registration is abandoned as `Failed` with `Uncertain`, recorded by `gohan.run.abandoned`. The selected runtime decodes the checkpoint and drives recovery; `driveRecovered` does not replace it.
- **Live semantics for consumed decisions.** A checkpoint with a child token routes its recorded decision through the same `subflowResumer` seam as live resume. Child re-suspension, parent settlement, history reload, authorization and approval lineage match live resume. An edit changes only the active request, preserves the pending tail and follows live approval generation and invalidation rules.
- **Idempotent recovery.** Token-fenced acquisition and recorded consumption remain authoritative. A repeated sweep does not repeat a child effect or append a duplicate parent result, including after interruption between child completion and parent settlement. Recovery fails closed when durable state cannot establish the outcome.
- **Isolated sweep failures.** The preempted, stale and consumed passes collect per-run failures and continue independent candidates. Candidate, discovery and cleanup errors are joined. Cancellation starts no new work and returns its cause with earlier failures. `ErrRunActive`, `ErrRunNotActive` and `ErrTokenMismatch` are expected contention refusals where applicable; other reclaim and resume-lease failures are reported and counted once per failed operation.
- **Run-specific cancellation.** The located run keeps its mode. A shadow run is signaled without waiting on the primary session lease; a primary run retains the bounded lease wait.

## Consequences

- Registered native flows can recover without a separate runtime registration, while explicit overrides govern both decoding and execution.
- Consumed child decisions preserve the same boundaries as live resume, without duplicating effects or results across sweeps.
- A failed candidate no longer starves independent recovery work, and operational acquisition failures remain visible to the caller.
- Shadow cancellation does not wait for an unrelated primary lease.

## References

- [`core/recover.go`](../../core/recover.go) - recovery passes, replay and recovered drive.
- [`core/recover_preempted.go`](../../core/recover_preempted.go) - preempted checkpoint recovery.
- [`core/resume.go`](../../core/resume.go) - live decisions, child routing and settlement.
- [`core/conversation.go`](../../core/conversation.go) - run lookup and cancellation.
- [`core/subflow_chain.go`](../../core/subflow_chain.go) - child resume seam.
- [`core/flow_tool.go`](../../core/flow_tool.go) - sub-flow tool and child resume.
- [`core/build_options.go`](../../core/build_options.go) - explicit recovery runtime registration.
- [ADR-0146](0146-consumed-preempted-checkpoints-are-recoverable.md) - consumed preempted checkpoint recovery.
