## MODIFIED Requirements

### Requirement: Run lifecycle ordering

`Drive` MUST be the only loop for `native`, `eino` and `adkgo` alike: it applies `RunLimits`, emits events, persists per ADR-0048, runs `Replay` as re-execution of `Step` over recorded results, and re-drives `Resuming` runs from the stored `ResumeInput`. Callers MUST apply the resume input to the restored state before calling `DriveResume`. A runtime MUST NOT emit `Done`; the harness emits it after `Runs.Finish` returned.

#### Scenario: suspend order
ID: `runtime.suspend-order`
- WHEN a run suspends for `HumanApproval`
- THEN the assistant message with the pending `ToolUse` is in `SessionLog`, the checkpoint exists, `Runs` shows `Suspended` with the token, and only then is `Suspended` emitted

#### Scenario: append before tool
ID: `runtime.append-before-tool`
- WHEN the model returns a `ToolUse`
- THEN, when the call is `Idempotent`/`SideEffect`, the assistant message with its pending calls is appended and `HistoryVersion` advanced before the gate runs; a `ReadOnly` call is appended together with its result at step end (`recovery`)

#### Scenario: done after finish
ID: `runtime.done-after-finish`
- WHEN a run completes
- THEN `Runs.Finish` has been called before `Done` is observable on the stream, and `Done` is the last event
