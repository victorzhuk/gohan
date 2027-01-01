## ADDED Requirements

### Requirement: Dedicated bloat soak lane

`stores.bloat-bound` MUST retain the 1M-cycle requirement while executing in a dedicated 30m verification lane separate from `TestMigrations`, using a `deadTupleBound` strict enough to fail without autovacuum.

Only a completed non-short run of 1,000,000 cycles with autovacuum enabled can satisfy `stores.bloat-bound`. The gate MUST reject missing or skipped soak evidence.

#### Scenario: Bloat soak enforces real autovacuum bound in dedicated lane
ID: `stores.bloat-bound-strict`
- **WHEN** a separate disposable control runs the same workload with autovacuum disabled
- **THEN** the control observes a dead-tuple bound violation. A timeout or unrelated SQL error fails the scenario

### Requirement: PostgreSQL and Redis store parity

PostgreSQL MUST match Memory on audit hash fields (`ReleaseID`, `Variant`, `PromptName`, `PromptVersion`), `SessionLog` authorization and title setting, `Journal.Unknown`, `FinishWithReason`, `RunSignal` locking/order, `Outputs.EraseSubject` cleanup, and error sentinels.

Redis MUST update stream data and expiry indexes atomically for run erasure and expiry. It MUST preserve unrelated runs and report unsupported deployment modes before mutation.

#### Scenario: PostgreSQL audit chain passes stores.Reconstruct
ID: `stores.pg-audit-reconstruct-parity`
- **WHEN** PostgreSQL persists audit records carrying `ReleaseID`, `Variant`, `PromptName`, and `PromptVersion` and runs concurrent `Purge`
- **THEN** `stores.Reconstruct` reports zero `ChainBreak` entries

#### Scenario: Redis EventLog supports erasure and run-scoped expiry
ID: `stores.redis-event-erasure-and-expiry`
- **WHEN** `EraseRuns` removes selected runs from `adapter/redis.EventLog`
- **THEN** their streams and expiry entries disappear together. Other runs remain readable
- **WHEN** `ExpireRuns` applies a cutoff to selected runs during concurrent appends
- **THEN** only events strictly before the cutoff expire. Later events and events at the cutoff remain readable and indexed
- **AND** an empty window preserves sequence counters and compaction fingerprints. A cursor below the next sequence returns an error wrapping `ErrStaleCursor`
