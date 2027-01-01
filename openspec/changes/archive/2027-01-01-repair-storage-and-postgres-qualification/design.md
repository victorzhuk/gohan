# Design

## Context

`adapter/postgres` is currently `statusPending` because `TestMigrations` timed out at 10m in hosted CI. A suspected contributor is `t.Run("stores.bloat-bound", ...)` running 1M fsynced `Reserve` + `Complete` cycles (10M SQL round-trips across a 4-connection default pool) inside `TestMigrations`, with a vacuous `deadTupleBound` (`2*cycles+64`). Auditing `core/stores/`, `adapter/postgres/`, `adapter/redis/`, and `testkit/storetest/` surfaced 4 critical defects and significant backend parity drift.

**ADR reservation:** `ADR-0256` records the dedicated 30m `stores.bloat-bound` lane, new PostgreSQL migrations, `adapter/redis` Cluster/hash-tag contract, and durable optional-interface additions.

## Decisions

- **Bloat soak qualification:** Split `stores.bloat-bound` out of `TestMigrations`. Run 1M reserve/complete cycles in a dedicated 30m lane. Retain the p99 reserve latency check. Fold `clock_timestamp()` into `reserveOnTx`, size `pgxpool` `MaxConns >= workers`, and tighten `deadTupleBound` to a fraction of `cycles` that fails without autovacuum.
- **PostgreSQL `SessionLog` & `Build`:** Default `NewSessionLog` to `types.PrincipalFrom` and wire `WithSessionPrincipals`, `WithSessionDependents(runs, outputs, checkpoints, notes)`, and `WithSessionLeases(runs)` in `postgres.Build`. Fix `SetGeneratedTitle` to cast `convert_from(payload, 'utf8')::jsonb` (or rely on the locked `FOR UPDATE` row check) and enforce authorization parity. Separate write-path reads (`session:write`) from public history reads (`session:read`), and remove `FOR UPDATE` from read-only `Meta`, `WorkspaceMeta`, and legacy `Load`.
- **PostgreSQL erasure & outputs:** Constrain `output_claim` deletes to locked `ref = ANY($3)` and delete unclaimed `output_record` rows by ref OR owner (`(o.ref = ANY($3) OR (o.tenant = $1 AND o.subject = $2)) AND NOT EXISTS (...)`). In `EraseSessions`, lock `session_record FOR UPDATE`, `defer rows.Close()`, collect `session_blob` refs strictly from locked non-held sessions, merge `checkpointBlobRefs(cps)` into `report.BlobRefs`, run `subtreeRefusal` on descendants, and delete `session_workspace` rows in `removeSession`. Call `lockSession` in `SetWorkspaceMeta`, `ImportWorkspaceMeta`, `Delete`, `Purge`, and `EraseSessions`.
- **PostgreSQL history retirement safety:** Omit `history` on `INSERT` when `plan.rowsOnly` is true, read metadata only in `SessionWorkspaceMeta`, and always verify `int64(len(envelopes)) == version` before overwriting `session_record.history` in `ReconstructLegacyHistory`. Keep `00013` staged until a future contracting release.
- **PostgreSQL migrations & durability:** Add follow-up migrations (never editing `00003`) for: updating `stamp_notes_write()` to respect explicit `WithClock` timestamps, durable `session_workspace_cleanup` / run-eviction pending rows / run-ID reuse guard, and optional `RunCostRecorder`/`RunSpendRecorder` columns. Use `context.WithoutCancel` (bounded timeout) on every `tx.Rollback`.
- **Audit & journal parity:** Align `adapter/postgres/audit.go:auditHash` byte-for-byte with `core/stores/audit.go:auditHash` (include `ReleaseID`, `Variant`, `PromptName`, `PromptVersion`). Serialize `Purge`/`reseal` under `pg_advisory_xact_lock` in one tx. Track `prevBySession` in `MemoryAuditLog.resealLocked`. Make `MemoryJournal.Complete`/`CompleteModel` refuse `State != Reserved`, include `Completed` + `Outcome == Unknown` in `postgres.Journal.Unknown`, and unify `expires_at`.
- **Redis Cluster & EventLog:** Increase `Pool.Spend` `PEXPIRE` to `9*24h`, reject negative/`NaN`/`Inf` cost, gate `CostAnomaly` once per pool/day, use `{pool:<name>}` hash tags (and decide hash-tag vs standalone-only enforcement for `EventLog` in ADR-0256), pass `nowMS` to `bucketScript` when `WithClock` is set, add random prefix to `waitSeq`, and reject zero-cap classes. Make `EventLog.Expire` index updates atomic in Lua, handle `afterSeq < 0` -> `"-"`, detect `MAXLEN` gaps, avoid double-marshal, and implement `EraseRuns` + `ExpireRuns`.
- **Conformance coverage:** Expand `testkit/storetest` with tests for every gap above and bind `CheckpointsLifetime` in `adapter/postgres/storetest_bind_test.go`.

## Qualification boundaries

Wave 2 owns the optional store interfaces. Implement their PostgreSQL counterparts against the approved signatures. Verify the control and erasure fences, run progress and pending cleanup across independent connections and restart. Keep the published root pin constraint during isolated verification.

The short PostgreSQL leg can run a smoke check under a different name. Feed the dedicated non-short soak result into the same coverage gate. Allow setup and teardown time outside the 30m test deadline. Require both the positive soak and a negative control that detects excess dead tuples. A timeout or database error cannot satisfy the control.

## Verification

Run `timeout 5m go test -timeout 5m -race -p 2 -parallel 2 ./core/stores/... ./testkit/storetest/...`, `timeout 35m go -C adapter/postgres test -tags full -timeout 30m -p 2 -parallel 2 ./...`, `timeout 10m go -C adapter/redis test -tags full -timeout 10m -p 2 -parallel 2 ./...`, and `just adapters-verify -- -mod adapter/postgres` (requires Docker). Test the eligible candidate in an isolated checkout. The explicit `-mod` selector rejects a pending entry before executing conformance. Land the status change only with passing evidence for that candidate. Keep `statusPending` if the published root pin lacks required APIs or any witness fails.
