## MODIFIED Requirements

### Requirement: Graceful shutdown

Foreign runs MUST use native runtime preemption and pass the run context unchanged to model and tool calls. Cancellation aborts the current model call, drops unappended assistant deltas and stops subsequent components. Successful Shutdown MUST release the in-flight registry. Close MUST run only after a Shutdown that returned nil, releasing the in-flight registry and the shutdown flag; afterwards no call recreates either entry and admission keeps returning `ErrShuttingDown`.

#### Scenario: shutdown rejects new work
ID: `runtime.shutdown-rejects-new`
- WHEN `Shutdown` has been called and a client calls `Send`
- THEN `ErrShuttingDown` is returned before `Runs.Start` and `Ready()` is false

#### Scenario: preempt at safe point
ID: `runtime.shutdown-preempts-at-safe-point`
- WHEN `Shutdown` is called while a run is between two turns
- THEN a checkpoint is written, `Runs.Suspend` records the token, `Suspended{Preempted}` is the last event and `Shutdown` returns nil

#### Scenario: side effect completes before preemption
ID: `runtime.shutdown-side-effect-completes`
- WHEN `Shutdown` is called while a `SideEffect` tool is executing under the cancel shield
- THEN the tool completes, its result is journaled and appended, and preemption happens at the following safe point

#### Scenario: partial model call dropped
ID: `runtime.shutdown-partial-model-call-dropped`
- WHEN `Shutdown` is called while assistant deltas are streaming
- THEN the model call is aborted, no assistant message is appended, and the resumed run re-issues the model call for the same turn

#### Scenario: client continues a preempted run
ID: `runtime.preempted-resume-continue`
- WHEN a client receives `Suspended{Preempted, Token}` and calls `Resume(token, Continue())` on another pod
- THEN the run continues from the checkpoint with `Seq` following the last delivered event and no approver is required

#### Scenario: grace exhausted
ID: `runtime.shutdown-grace-exhausted`
- WHEN the `Shutdown` ctx expires while a `SideEffect` tool is still executing
- THEN `Shutdown` returns `ErrShutdownIncomplete` naming the run and the run is later reclaimed as stale by `Recover`

#### Scenario: close releases stack state
ID: `runtime.close-releases-stack-state`
- WHEN `Close` is called on a stack after `Shutdown` returned nil
- THEN the stack-keyed in-flight and shutdown registries hold no entry for it
- AND a later `Send` still returns `ErrShuttingDown` without recreating either entry, and a rebuilt stack starts with empty state

#### Scenario: close refuses an incomplete shutdown
ID: `runtime.close-refuses-incomplete`
- WHEN `Close` is called while a run is still in flight or after `Shutdown` returned `ErrShutdownIncomplete`
- THEN `Close` refuses without releasing either registry
- AND the incomplete runs stay tracked and remain reclaimable as stale by `Recover`
