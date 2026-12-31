## ADDED Requirements

### Requirement: Remote attach termination and bounded detached preparation

Remote `AttachStream` MUST refresh durable run state after an empty catch-up and terminate explicitly if the run ended without a terminal event. Detached credential resolution MUST execute on the detached worker under its bounded wall-clock context with lease heartbeat active.

```go
var ErrTerminalEventMissing = errors.New("gohan: run ended without a terminal event")
```

#### Scenario: Remote AttachStream terminates when run ends without terminal event
ID: `streams.remote-attach-terminates`
- **WHEN** a remote `AttachStream` observes an empty catch-up and the durable run row is now terminal without a stored terminal event
- **THEN** `AttachStream` surfaces an explicit error instead of polling indefinitely

#### Scenario: Detached credential resolution obeys wall-clock bound
ID: `streams.detached-cred-bounded`
- **WHEN** a detached `Send` encounters a stalled credential source
- **THEN** `Send` does not block synchronously on `context.Background()` and the worker respects the wall-clock deadline and lease heartbeat
