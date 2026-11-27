# Tasks

Keep all implementation and closure gates open until their evidence exists. Release stages follow the barriers in `design.md`.

## 1. Contract and planning

- [x] 1.1 Finalize the stores delta and ADR. Record the historical 00003 skew and immutable-file exception.
- [x] 1.2 Register each new scenario and bind it to an executing test. Keep existing scenarios and port contracts.

## 2. Migration guards

- [x] 2.1 Reject unmarked new migrations before execution. Permit the exact historical 00003 only. Test a fresh install, altered 00003, an unmarked future migration, malformed floor, and a marked floor below and at the declared reader version.
- [x] 2.2 Document that an absent contraction marker is a review failure, not an automatically detected SQL property. Document a safe historical 00003 operator procedure without asserting that restarting readers after conversion protects old writers.

## 3. Expand and transition

- [x] 3.1 Add an expand-only migration for ordered message rows, progress, and required indexes. Preserve the legacy column and old binary compatibility. Do not run a corpus backfill inside `Migrate`. Keep retirement out of this release's head.
- [x] 3.2 Implement a bridge release that reads legacy history and atomically maintains both forms. Cover `Append`, `AppendCompaction`, creation, deletion, and the actual core fork path. Preserve message IDs, envelopes, version increments, conflict sentinels, authorization, and rollback. Test legacy and bridge readers and writers concurrently.
- [x] 3.3 After the legacy-writer fleet barrier, run an operator-driven, resumable backfill in bounded committed transactions. Reset potentially stale pre-barrier rows once under the session lock. Copy ordinal ranges under that lock with durable progress. Detect conflicts, gaps, divergent envelopes, empty histories, and interrupted retries. Reconcile every session against legacy history, versions, and metadata while bridge writes continue. Block cutover on any mismatch.
- [x] 3.4 Add consistent row-based reads and bounded row-only writes. Require completed reconciliation and proof that legacy readers and writers stopped before row-only writes. Preserve consistent snapshots, multi-message and empty appends, concurrent creation, compaction retry, fork prefix, and session page contracts. Test concurrent writers and return `types.ErrVersionConflict` for stale versions.
- [x] 3.5 Stage the floor-marked drop migration at `adapter/postgres/migrations-retire/00011_session_history_retire.sql`, outside the embedded migration set. Test fresh and upgraded schemas, the floor refusal and the reversal shape. Define backup restoration before a downgrade after row-only writes. The release-time gates — proof that no deployed process references the column and row-completeness verification — stay in the operator runbook (`docs/design/adapters.md`) and run at promotion.
- [x] 3.6 Provide the actual operator invocation, bounded batch limits, progress and error reporting, reconciliation, fleet inventory, rollback, and backup procedures. Test interruption, restart, a concurrent bridge append, and a failed verification barrier.

## 4. Purge and index

- [x] 4.1 Select candidates without history using `LastActivity` and both ordinary and archived retention rules. Lock and recheck eligibility before deletion. Preserve pin, hold, active-run and checkpoint rules, session-before-run lock order, cursor pruning, and dependent deletion semantics.
- [x] 4.2 Test fresh, aged, archived, pinned, held, active and suspended sessions. Race selection with append, pin, hold, and archive changes. Inject a transactional dependent failure and prove rollback. Assert query shape and candidate reads without assuming tracer byte counts.
- [x] 4.3 Remove history from metadata and listing page reads. Test existing frozen membership, live metadata, owner, filters, expiry, deleted-member, and continuation behavior.

## 5. Verification and closure

- [x] 5.1 Run short migration and store tests. Run the full-tag Postgres container suite and execute the new bound scenarios. Measure append work for short and long histories with an instrument that observes actual history access or transfer.
- [x] 5.2 Run `task lint`, `task spec`, and `task test`. Run the targeted migration, paging, retention, compaction, skew, rollback, and full-tag lanes. Record executed subtests and any unavailable prerequisites.
- [x] 5.3 Update the adapter runbook, ADR, scenario registry, generated types index, and `CHANGELOG.md`. Record release barriers and evidence before closing the change.
