# ADR-0256: Storage parity and PostgreSQL qualification

Status: accepted

## Context

`adapter/postgres` is `statusPending` because `TestMigrations` timed out at 10m in hosted CI. The `stores.bloat-bound` soak (1M fsynced reserve/complete cycles) runs inside `TestMigrations` with a vacuous dead-tuple bound. Auditing `core/stores/`, `adapter/postgres/`, `adapter/redis/`, and `testkit/storetest/` surfaced critical defects and backend parity drift. This ADR records the qualification lane, migration policy, Redis cluster contract, and durable optional-interface additions.

## Decision

1. **Dedicated bloat lane.** Split `stores.bloat-bound` out of `TestMigrations` into a non-short 30m lane. Retain the p99 reserve-latency check. Fold `clock_timestamp()` into `reserveOnTx`, size `pgxpool` `MaxConns >= workers`, and tighten `deadTupleBound` to a fraction of cycles that fails with autovacuum disabled. Require a positive soak and a negative control that detects excess dead tuples. A timeout or database error cannot satisfy the control. `TestMigrations` stays within 10m.
2. **Session principals and dependents.** Default `NewSessionLog` to `types.PrincipalFrom`. Wire `WithSessionPrincipals`, `WithSessionDependents(runs, outputs, checkpoints, notes)`, and `WithSessionLeases(runs)` in `postgres.Build`. Separate write-path reads (`session:write`) from public history reads (`session:read`); remove `FOR UPDATE` from read-only `Meta`, `WorkspaceMeta`, and legacy `Load`.
3. **Erasure and outputs.** Constrain `output_claim` deletes to locked refs; delete unclaimed `output_record` by ref OR owner with a held-session exclusion. In `EraseSessions`, lock `session_record FOR UPDATE`, defer `rows.Close()`, collect blob refs from locked non-held sessions, merge checkpoint blob refs, run `subtreeRefusal` on descendants, and delete `session_workspace` in `removeSession`. Call `lockSession` in `SetWorkspaceMeta`, `ImportWorkspaceMeta`, `Delete`, `Purge`, and `EraseSessions`. Avoid nested pool checkout in the live-lease probe.
4. **History retirement safety.** Omit `history` on `INSERT` when `plan.rowsOnly`; read metadata only in `SessionWorkspaceMeta`; verify `int64(len(envelopes)) == version` before overwriting history. Run the shared `reconcileHistoryAll` path in a `REPEATABLE READ READ ONLY` transaction with `COALESCE(ID, '')`. Keep `00013` staged until a contracting release; reserve a later retirement migration version.
5. **Migrations and durability.** Add follow-up migrations (never editing immutable `00003`) for `stamp_notes_write()` respecting `WithClock`, durable `session_workspace_cleanup`, run-eviction pending rows, run-ID reuse guard, and optional `RunCostRecorder`/`RunSpendRecorder` columns. `Runs.Start` fencing admits fresh sessions and refuses post-erasure reuse. Use `context.WithoutCancel` with a bounded timeout on every `tx.Rollback`.
6. **Audit and journal parity.** Align `adapter/postgres/audit.go:auditHash` byte-for-byte with `core/stores/audit.go` (include `ReleaseID`, `Variant`, `PromptName`, `PromptVersion`). Serialize `Purge`/`reseal` under `pg_advisory_xact_lock` in one transaction. Track `prevBySession` in `MemoryAuditLog.resealLocked`. Refuse double `Complete`/`CompleteModel`; include `Completed` + `Outcome == Unknown` in `Journal.Unknown`; unify `expires_at`.
7. **Redis cluster and EventLog.** Raise `Pool.Spend` `PEXPIRE` to `9*24h`; reject negative/`NaN`/`Inf` cost; gate `CostAnomaly` once per pool/day. Use `{pool:<name>}` hash tags; enforce hash-tag routing for `EventLog` in Cluster mode (standalone allowed). Pass `nowMS` under `WithClock`, add a random prefix to `waitSeq`, reject zero-cap classes. Make `EventLog.Expire` index updates atomic in Lua, handle `afterSeq < 0` -> `"-"`, detect `MAXLEN` gaps, preserve sub-millisecond expiry cutoffs, detect interior expiry gaps, and implement `EraseRuns` + `ExpireRuns`.
8. **Conformance.** Expand `testkit/storetest` for every gap above; bind `stores.pg-audit-reconstruct-parity` and `stores.redis-event-erasure-and-expiry` to the real backends; bind `CheckpointsLifetime` in `adapter/postgres/storetest_bind_test.go`.

## Consequences

- The bloat soak qualifies PostgreSQL on its own deadline; a short smoke run carries no qualifying scenario ID.
- Land the `statusEligible` change only with passing isolated-candidate evidence; keep `statusPending` if the published root pin lacks required APIs or any witness fails.
- Memory and PostgreSQL backends share cursor, tie-break, expiry-discontinuity, and held-session erasure semantics.
