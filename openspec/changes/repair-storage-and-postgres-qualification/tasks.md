# Tasks

## 1. Decision record

- [ ] 1.1 Write `docs/adr/0256-storage-parity-and-postgres-qualification.md` covering dedicated 30m `stores.bloat-bound` lane, new PostgreSQL migrations, `adapter/redis` Cluster/hash-tag contract, `RunSpendRecorder`/`SessionWorkspaceCleanup`/`RunEvictionCompleter` schema additions, and cross-owner cascade erasure semantics. Verify numbering follows `0255`.

## 2. Memory store fixes (`core/stores/`)

- [ ] 2.1 Fix `MemorySessionLog.subtreeLocked`/`checkSubtreeLocked` nil-pointer panic on deleted linked children, prune `kidsOf` on `removeLocked`, reject cycles in `Link`, propagate `ctx` to memory cascade dependents, and fix `Sessions` terminal cursor/tie-break (`core/stores/session_memory.go`).
- [ ] 2.2 Track `prevBySession` in `MemoryAuditLog.resealLocked` (`core/stores/audit.go`), reject double `Complete`/`CompleteModel` in `MemoryJournal` (`core/stores/journal_memory.go`), return `bool` from `dropIfUnclaimed` in `MemoryOutputs.EraseSubject` (`core/stores/outputs.go`), and wrap `types.ErrInputInvalid` in `MemoryCheckpoints.Put` (`core/stores/checkpoint_memory.go`). Verify group 2 with `timeout 2m go test -timeout 2m -race -p 2 ./core/stores/...`.

## 3. PostgreSQL critical fixes, locking, and erasure (`adapter/postgres/`)

- [ ] 3.1 Fix `SetGeneratedTitle` (`convert_from(payload, 'utf8')::jsonb` + principal auth) in `adapter/postgres/session.go:1731-1777`. Default `NewSessionLog` to `types.PrincipalFrom` and wire principals, dependents, and lease holder in `adapter/postgres/stack.go:24-35`.
- [ ] 3.2 Fix `Outputs.EraseSubject` shared-blob leak and claim lock scoping (`adapter/postgres/outputs.go:95-134`). Fix `Stores.EraseSubject`/`SessionLog.EraseSessions` (held-session blob refs, checkpoint blob refs, `FOR UPDATE`, `defer rows.Close()`, `subtreeRefusal` on descendants, `session_workspace` deletion in `removeSession`, `lockSession` in `SetWorkspaceMeta`/`ImportWorkspaceMeta`/`Delete`/`Purge`/`EraseSessions`).
- [ ] 3.3 Align `AuditLog.auditHash`/`auditCompactionEqual` with `core/stores/audit.go` and serialize `Purge`/`reseal` under `pg_advisory_xact_lock` in one tx (`adapter/postgres/audit.go`). Lock `run_record FOR UPDATE` in `Runs.Signal`, add `ORDER BY seq` CTE in `Drain` (`runs.go`), preserve `StopLimit`/`StopHandedOff` and store clock in `FinishWithReason`/`FinishWithEndpoint` (`runs_notices.go`).
- [ ] 3.4 Persist derived `PublicationID` in `AppendCompaction` (`session.go:707-711`). Fix `Sessions` `Control: &ControlAgent` (`COALESCE(..., '0')`) + principal check, write-path `session:write` auth in `Load`/`Control`, and non-locking reads in `Meta`/`WorkspaceMeta`/legacy `Load`.
- [ ] 3.5 Fix `Journal.Unknown` (`Completed`+`Outcome==Unknown`), `Complete` `expires_at` drift, `reserveOnTx` clock read after lock, and `mapPartitionErr` on UPDATEs and compaction INSERTs. Quote `schema.table` in `partition.go`/`maintain.go`, use `context.WithoutCancel` in all 18 `tx.Rollback` sites + defer `Maintain` unlock after lock, gate `reapDeadRuns` by `Retention`, fix `ErrNoPrincipal`/`ErrRunIDExists`/`ErrGenerationExhausted` sentinels, add `WithSessionAudit` (`hold_set`/`hold_cleared`) and `RegionProvider` across Postgres stores, and add tie-breakers + `limit <= 0` clamps in `Preempted`/`Stale`/`ResumeReady`.

## 4. PostgreSQL migrations, retirement safety, and optional interfaces

- [ ] 4.1 Fix staged `00013` compatibility (`Append` `rowsOnly` omitting `history`, `SessionWorkspaceMeta` reading metadata only), enforce `int64(len(envelopes)) == version` unconditionally in `ReconstructLegacyHistory`, and run `ReconcileHistory` in a `REPEATABLE READ READ ONLY` tx with `COALESCE(ID, '')` in `historyCopyStep`.
- [ ] 4.2 Add follow-up migrations (preserving immutable `00003`) for `stamp_notes_write()` + `Notes.Write` respecting `WithClock`, durable `SessionWorkspaceCleanup`, `RunCostRecorder`/`RunSpendRecorder`, `RunEvictionCompleter`, fenced `Runs.Start` (checking session existence/FK), and run-ID reuse guard while erasure is pending. Implement the Wave 2 control and generation fences, `RunProgressRecorder` and restart discovery alongside completion. Test stale writes, pending cleanup and restored budgets across restart. Verify down/up migration cycle tests pass.
- [ ] 4.3 Separate `stores.bloat-bound` 1M soak out of `TestMigrations` into its own 30m lane, fold `clock_timestamp()` into `reserveOnTx`, size pool `MaxConns >= workers`, and tighten `deadTupleBound` (`adapter/postgres/migrate_bloat_test.go`). Keep `TestMigrations` within 10m. Wire the non-short soak into `tools/spec_legs.py`, CI and isolated adapter verification. Require terminal passes for `stores.bloat-bound` and `stores.bloat-bound-strict`. Give the 1,000-cycle smoke run no qualifying ID. Assert the bound detects excess tuples with autovacuum disabled on a disposable fixture.

## 5. Redis fixes (`adapter/redis/`)

- [ ] 5.1 Update `adapter/redis/budget.go` (`PEXPIRE` `9*24h`, reject negative/`NaN`/`Inf` cost, deduplicate `CostAnomaly`) and `adapter/redis/pool.go` (`{pool:<name>}` hash tags, `nowMS` under `WithClock`, random prefix on `waitSeq`, reject zero-cap classes).
- [ ] 5.2 Update `adapter/redis/events.go` and `scripts.go` (atomic Lua index update on `Expire`, `afterSeq < 0` -> `"-"`, `MAXLEN` gap check, single marshal on zero `Meta.Time`, Cluster hash-tag/standalone enforcement per ADR-0256, and implement `EraseRuns` + `ExpireRuns`).

## 6. Conformance expansion and Postgres qualification

- [ ] 6.1 Expand `testkit/storetest/` for `Unknown`, double-`Complete`, `ReleaseID`/`Variant`/`PromptName`/`PromptVersion` + `stores.Reconstruct`, interleaved-session `Purge`, `FinishWithReason`, `ErrRunIDExists`, concurrent `Signal` vs `MaxPendingSignals`/`Finish`, `Drain` order, `SessionTitleSetter`, `ControlAgent` + tie-break/cursor, `ErrNoPrincipal`, deleted-child cascade, `afterSeq < 0`, `EraseRuns`, and `ExpireRuns`. Bind `stores.pg-audit-reconstruct-parity` and `stores.redis-event-erasure-and-expiry` to the real backends. Bind `CheckpointsLifetime` in `adapter/postgres/storetest_bind_test.go`.
- [ ] 6.2 Test a candidate with `statusEligible` in an isolated checkout. Keep the integrated status pending until that candidate passes every check. Run `timeout 5m go test -timeout 5m -race -p 2 ./core/stores/... ./testkit/storetest/...`, `timeout 35m go -C adapter/postgres test -tags full -timeout 30m -p 2 ./...`, `timeout 10m go -C adapter/redis test -tags full -timeout 10m -p 2 ./...`, `just lint`, `just spec`, and `just adapters-verify -- -mod adapter/postgres` (requires Docker). Remove the 7 consumed rows from `docs/backlog.md` upon archive.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
