## ADDED Requirements

### Requirement: Recovery handles unwired checkpoints, lookup errors, settled replays, and concurrency

`Stack.Recover` MUST skip checkpoint-dependent work when `Checkpoints` is nil, propagate `Runs.ByID` errors other than not-found, and isolate or serialize concurrent uses of `WithRecoveryRuntime`. Native recovery MUST use recorded admissions and pending calls when available, use only this run's history for reconstruction, reuse prepaid slots, and skip a persisted resume decision only when its result identifies the same run and checkpoint snapshot.

#### Scenario: Recover does not panic with nil Checkpoints
ID: `recovery.nil-checkpoints-safe`
- **WHEN** `Stack.Recover` runs with `Runs` wired and `Checkpoints == nil` over preempted or stale `Resuming` runs
- **THEN** recovery does not panic and continues remaining independent sweep passes

#### Scenario: ByID failure propagates instead of reading as missing
ID: `recovery.byid-error-propagates`
- **WHEN** `Runs.ByID` returns a store error during recovery lookup or terminal verification
- **THEN** recovery records and returns the lookup failure instead of treating the row as absent or terminal

#### Scenario: Replay skips already-persisted resume decision
ID: `recovery.replay-skips-settled-resume`
- **WHEN** a live resume persists its tool result and crashes before writing the next checkpoint
- **THEN** recovery detects the durable settlement and advances past it without hitting `ErrVersionConflict`

#### Scenario: Concurrent recovery sweeps isolate runtime state
ID: `recovery.concurrent-runtime-isolated`
- **WHEN** two concurrent `Recover` sweeps reclaim runs of the same flow using `WithRecoveryRuntime`
- **THEN** neither sweep overwrites the other's runtime wiring

#### Scenario: Pending batch is not double-charged on recovery
ID: `recovery.pending-batch-not-double-charged`
- **WHEN** a run with `MaxToolCalls: 1` crashes after admitting one pending call and `Recover` replays it
- **THEN** recovery replays the call on its prepaid slot without failing `ErrBatchOverrun` or counting prior runs
