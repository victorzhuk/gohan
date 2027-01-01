# Proposal

## Why

The storage layer (`core/stores/`, `adapter/postgres/`, `adapter/redis/`) and `testkit/storetest/` contain 4 critical and 33 high/medium/low defects at baseline `4356bc5`, and `adapter/postgres` remains `statusPending` in `tools/adapterverify/main.go`. Most critically: PostgreSQL `SetGeneratedTitle` crashes on every call (`bytea -> unknown`) and skips auth; `postgres.Build` wires an unusable `SessionLog` (no principals, dependents, or lease holder); `Outputs.EraseSubject` permanently leaks shared content-addressed blobs; `MemorySessionLog.subtreeLocked` panics on deleted linked children and `Link` allows cycles; hosted `TestMigrations` times out at 10m because it nests the 1M-cycle `stores.bloat-bound` soak (with a vacuous dead-tuple bound); PostgreSQL `auditHash` omits release/prompt fields, breaking `stores.Reconstruct`; `Runs.Signal` lacks `FOR UPDATE` and `Drain` lacks `ORDER BY seq`; `FinishWithReason` drops `StopLimit`/`StopHandedOff`; staged `00013` breaks `rowsOnly` new-session inserts and `SessionWorkspaceMeta`; `ReconstructLegacyHistory` wipes unbackfilled `history` by default; `EraseSubject` leaks held-session blob refs; and Redis `Pool.Spend` sets 48h expiry on 7d baselines while Cluster hits `CROSSSLOT` errors.

Findings owned here: `arch5-5`, `st5-1`, `st5-2`, `st5-3`, `st5-5`, `st5-6`, `st5-7`, `st5-8`, `st5-9`, `st5-10`, `st5-11`, `st5-12`, `st5-13`, `st5-14`, `st5-15`, `st5-16`, `st5-17`, `st5-18`, `st5-20`, `st5-21`, `st5-22`, `st5-23`, `st5-24`, `st5-25`, `st5-26`, `st5-27`, `st5-28`, `st5-31` (storetest side), `st5-32`, `st5-33`, `st5-34`, `st5-35`, `st5-36`, `st5-39`, `st5-40`, `st5-41`, `spec5-4` (bloat side) (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes 7 rows from `docs/backlog.md`: remove metadata row lock, align PostgreSQL load authorization, review PostgreSQL erasure evidence, review cross-owner/held-child cascade erasure, fence run creation against session erasure, propagate context to memory cascade dependents, and guard PostgreSQL run ID reuse.

## What Changes

- `core/stores/`:
  - Fix `MemorySessionLog.subtreeLocked`/`checkSubtreeLocked` nil-pointer panic on deleted linked child and reject cycles in `Link`.
  - Track per-session `prevBySession` in `MemoryAuditLog.resealLocked`.
  - Reject double `Complete`/`CompleteModel` in `MemoryJournal`, count only deleted refs in `MemoryOutputs.EraseSubject`, fix `MemorySessionLog.Sessions` terminal cursor and tie-break, wrap `types.ErrInputInvalid` in `MemoryCheckpoints.Put`, and propagate `ctx` to memory cascade dependents (`backlog`).
- `adapter/postgres/`:
  - Fix `SetGeneratedTitle` (`convert_from(payload, 'utf8')::jsonb` or locked-row check) and principal auth.
  - Default `NewSessionLog` to `types.PrincipalFrom` and wire principals, dependents (`runs, outputs, checkpoints, notes`), and lease holder in `postgres.Build`.
  - Fix `Outputs.EraseSubject` shared-blob leak and concurrent claim lock race.
  - Fix `TestMigrations` 10m timeout root cause and vacuous `deadTupleBound` (separate 1M `stores.bloat-bound` soak into its own 30m lane per ADR-0256, fold `clock_timestamp()` into `reserveOnTx`, size pool `MaxConns >= workers`, tighten `deadTupleBound`).
  - Match `AuditLog.auditHash` and `auditCompactionEqual` to `core/stores/audit.go`; serialize `Purge`/`reseal` under `pg_advisory_xact_lock` in one tx.
  - Lock `run_record FOR UPDATE` in `Runs.Signal`, add `ORDER BY seq` CTE in `Drain`, preserve `StopLimit`/`StopHandedOff` and store clock `now` in `FinishWithReason`/`FinishWithEndpoint`.
  - Persist derived `PublicationID` into `stored.Meta` in `AppendCompaction`.
  - Fix staged `00013_session_history_retire.sql` compatibility (`Append` `rowsOnly` `INSERT` omitting `history`, `SessionWorkspaceMeta` reading metadata only) and enforce `len(envelopes) == version` unconditionally in `ReconstructLegacyHistory`.
  - Fix `Stores.EraseSubject` / `SessionLog.EraseSessions`: exclude held sessions' blob refs, include checkpoint blob refs (`backlog`), add `FOR UPDATE` + `defer rows.Close()`, run `subtreeRefusal` on descendants (`backlog`), delete `session_workspace` rows in `removeSession`, call `lockSession` in `SetWorkspaceMeta`/`ImportWorkspaceMeta`.
  - Fix `SessionLog.Sessions` `Control: &ControlAgent` (`COALESCE(..., '0')`) and principal check; align write-path auth (`Load`/`Control` admitting `session:write`, `backlog`); remove `FOR UPDATE` on read-only `Meta`/`WorkspaceMeta`/legacy `Load` (`backlog`).
  - Fix `Journal.Unknown`, `Complete` `expires_at` drift, `mapPartitionErr` on updates/compaction inserts, quoted `schema.table` in `partition.go`/`maintain.go`, `context.WithoutCancel` in all 18 `tx.Rollback` sites + `Maintain` defer order, `reapDeadRuns` respecting `Retention`, error sentinel parity, `Notes` trigger & `WithClock` (follow-up migration), `WithSessionAudit` (`hold_set`/`hold_cleared`), `RegionProvider` across Postgres stores, `ReconcileHistory` snapshot tx + `COALESCE(ID, '')`, and `Preempted`/`Stale`/`ResumeReady` tie-breakers & negative limit clamps.
  - Add durable `SessionWorkspaceCleanup`, `RunCostRecorder`/`RunSpendRecorder`, `RunEvictionCompleter`, fenced `Runs.Start`, and run-ID reuse guard (`backlog`).
- `adapter/redis/`:
  - Raise `Pool.Spend` `PEXPIRE` from `48h` to `9*24h`, validate finite `cost >= 0`, deduplicate `CostAnomaly` alerts.
  - Add `{hash}` tags for Cluster compatibility (or document/enforce standalone), pass `nowMS` into `bucketScript` under `WithClock`, add random prefix to `waitSeq`, and reject zero-cap classes.
  - Make `EventLog.Expire` index update atomic in Lua, handle `afterSeq < 0` on empty stream + `MAXLEN` gap detection, avoid double-marshal on zero `Meta.Time`, and implement `stores.EventEraser` (`EraseRuns`) and `stores.RunEventExpirer` (`ExpireRuns`).
- `testkit/storetest/`: add legs for all uncovered invariants above and bind `CheckpointsLifetime` in `adapter/postgres/storetest_bind_test.go`.
- Re-qualify `adapter/postgres` via `just adapters-verify -- -mod adapter/postgres` (unblocking release qualification).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `stores`: clarify `stores.bloat-bound` verification lane separation (1M cycles in a dedicated 30m lane), `adapter/redis` Cluster/standalone contract, and durable Postgres schema additions (`SessionWorkspaceCleanup`, `RunSpendRecorder`, `RunEvictionCompleter`, `Notes` clock trigger migration, fenced `Runs.Start`/run-ID reuse guard).

## Impact

- Reserves **ADR-0256**.
- Includes new PostgreSQL migrations (following `00012_notes_written_at.sql`; `migrations-retire/00013` remains staged outside embedded `migrations/`).
- Consumes 7 rows from `docs/backlog.md` upon archive.
- Coordinates `requiredConformance["postgres"]` and `statusEligible` promotion with `repair-gates-and-tooling`.
