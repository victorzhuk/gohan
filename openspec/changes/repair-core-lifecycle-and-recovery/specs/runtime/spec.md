## ADDED Requirements

### Requirement: Full buffer stall detaches to durable delivery

When `StallGuard` fires with `StallDetach`, `streamHandoff` MUST switch to durable-only delivery and wake any producer blocked on a full buffer.

#### Scenario: Full buffer stall detaches worker to durable delivery
ID: `runtime.full-buffer-stall-detaches`
- **WHEN** a consumer blocks with a full `streamHandoff` buffer past `ConsumerStall`
- **THEN** the worker wakes, continues durable execution without waiting on the consumer, and finishes its lease

### Requirement: Cancellation persists settled shielded results and stop reason

Settled shielded tool results and terminal writes MUST run under a bounded `context.WithoutCancel` context. A pending cancel persisted as `StopCancelled` MUST NOT be overwritten by a runtime `StopLimit` in streamed `Done`.

#### Scenario: Cancellation persists settled shielded tool results
ID: `runtime.cancel-persists-shielded-result`
- **WHEN** caller cancellation occurs while a shielded side-effect tool executes
- **THEN** the returned result and terminal `Finish` record still persist under a bounded completion context

#### Scenario: Pending cancel stop reason survives runtime Done
ID: `runtime.cancel-stop-reason-preserved`
- **WHEN** `finishTurn` drains a cancel and records `StopCancelled` on the same step the runtime reports `StopLimit`
- **THEN** the streamed `Done` carries `StopCancelled` matching the durable run record

### Requirement: Preemption preserves pending batch calls

Preemption MUST serialize pending tool batch calls before advancing native phase to `batch`.

#### Scenario: Preemption preserves completed tool calls before batch
ID: `runtime.preemption-preserves-batch-calls`
- **WHEN** preemption fires between completing a model response with tool calls and executing the batch
- **THEN** the checkpoint carries the pending batch calls so resume executes them rather than dropping them

### Requirement: Native ControlWait preserves wake deadline

Native `ControlWait` MUST emit `AwaitingControl` with its `WakeAt` deadline rather than `HumanApproval`.

```go
type BatchOutcome int

const (
	BatchAllow BatchOutcome = iota
	BatchDeny
	BatchTaintDenied
	BatchAsk
	BatchControlWait
)
```

`BatchDecision.WakeAt` carries the deadline into `BatchSuspend.WakeAt` when `BatchSuspend.ControlWait` is true.

#### Scenario: Native ControlWait preserves wake deadline
ID: `runtime.control-wait-keeps-deadline`
- **WHEN** the native batch gate returns `ControlWait`
- **THEN** suspension records `AwaitingControl` with the computed `WakeAt` rather than `HumanApproval`

### Requirement: Repeated Shutdown shares completion outcome

Repeated or concurrent `Shutdown` calls MUST return the first call's outcome once available. A caller whose context expires while waiting returns its context error without interrupting the drain.

#### Scenario: Repeated Shutdown waits and shares result
ID: `runtime.shutdown-waits-and-shares-result`
- **WHEN** a second caller with a live context invokes `Shutdown` while the first is still draining or after it returned `ErrShutdownIncomplete`
- **THEN** the second caller waits for completion and receives the same outcome rather than returning `nil` early
