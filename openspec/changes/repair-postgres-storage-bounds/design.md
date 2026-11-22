# Design

## Deployment stages

The expand release creates `session_message`, migration progress state, and the indexes needed by the transition. It does not drop or change `session_record.history`. `Migrate` executes pending migrations in one transaction, so it must not perform the corpus backfill. The existing 00008 time partitions cover journal, audit, and event records, not session messages.

The bridge release reads legacy history and writes both representations atomically under the existing session lock. It supports concurrent legacy readers and writers because legacy history remains authoritative. A bridge write cannot establish row completeness while a legacy-only writer may still append. Every history mutation, including compaction and session creation, must participate. Preserve the existing core fork path rather than assuming Postgres has a `ForkSession` method.

Drain every legacy-only writer, including jobs and rollback targets, before starting backfill. Keep bridge writers active. A resumable operator-driven backfill processes bounded transactions. For each session it locks the session row, copies a bounded ordinal range from the authoritative JSON array, and commits its progress with the rows. Concurrent bridge appends use the same lock and write both representations. Insert conflicts must compare the existing envelope and fail on differences, not silently ignore them. Empty sessions need an explicit completion state. Never infer completion from the presence of any row.

Bridge writes before the writer barrier may leave stale rows. Once legacy-only writers are drained, reset each incomplete session's rows under its lock before copying. Delete bounded ordinal batches and persist a reset phase. Bridge writes during reset still update legacy history, which remains authoritative. Begin copying only after reset completes. Persist the phase change so retries cannot erase copied rows. Reconciliation must detect missing or divergent rows and block cutover.

The ordinal is a one-based position within a session, not a globally unique message ID. Store the full record envelope at `(session_id, ordinal)`. Preserve each message ID, origin, and schema version. Session version remains the append compare-and-set token and advances by the number of messages. Check legacy version, message count, and array length rather than assuming they agree. Refuse and report inconsistent data. Forked sessions can contain the same message IDs as their parent. Reconcile ordered envelope contents, counts, versions, metadata, and completion for every session before cutover.

Ship a row-capable release while bridge writers remain compatible. Its reads must obtain session metadata and ordered rows from one consistent database snapshot. Do not read partial row sets. The row-only writer is enabled only after an operational barrier proves backfill complete and all legacy-only readers and writers have stopped. A new or concurrently created session must be complete before it becomes visible to row-only readers. After the first row-only write, bridge or older binaries cannot safely resume until legacy history is reconstructed and reconciled.

The retirement release may drop `history` only after all processes that reference it have stopped, row completeness is proven again, and the operator provides the appropriate `after-reader` floor. The marker checks an operator declaration, not fleet membership or writer compatibility. The operator must independently prove both. Do not bundle the drop with the expand release: `TargetVersion=0` applies head. Record an explicit backup, restore, and rollback boundary. Restore legacy representation from rows and verify it before any downgrade after row-only writes. If reconstruction is unavailable, restore a consistent backup and account for writes after it before resuming service.

## Runtime contracts

`Append` checks `expectedVersion` while holding the session lock and returns `types.ErrVersionConflict` for stale writers. A uniqueness violation is not a substitute for that sentinel. A successful append stores only the new envelopes and metadata after cutover. Preserve authorization, generated IDs, multi-message and empty append behavior, timestamps, and atomic rollback. Handle concurrent creation. `AppendCompaction` retains identity-based retry and conflict behavior, including its committed version.

`Load` preserves envelope decoding and returns one consistent version and ordered history. The existing core fork operation uses a message ID as the inclusive fork point. Preserve its IDs, metadata, prefix, and refusal behavior. `Sessions` keeps its frozen membership, live metadata, filters, owner and expiry checks, and cursor semantics. Remove history from metadata and page queries without changing their behavior.

For purge, use the stored `LastActivity` contract, not `updated_at` alone: `UpdateSession` changes `updated_at` without changing activity. Include both ordinary and archived retention cutoffs. Lock each candidate before decoding its current metadata and recheck activity, archive state, pin and hold under that lock. Preserve active-run and checkpoint retention rules, cursor expiry cleanup, dependent cascades, and transaction rollback. Coordinate with existing session-before-run lock order. A concurrent append, pin, hold, or archive change must not permit deletion from stale eligibility.

Reject missing Up markers for new migrations before execution. Permit only the exact historical 00003 contents as the compatibility exception, and keep its bytes unchanged. A missing contract marker cannot be inferred from SQL by the existing marker parser. The review rule requires a marker for each contraction, and tests prove marked floors, malformed markers, and the historical exception.

## Evidence and operations

Test actual old, bridge, and row-capable binaries against the same schema. Exercise both reader and writer skew, interrupted backfill, retries, concurrent appends, empty sessions, multiple messages, compaction, fork prefixes, and rollback boundaries. Compare ordered envelopes and versions before and after each stage. Test stale append and creation races against the public sentinel.

Measure append work with an instrument that actually observes history data accessed or transferred. Compare identical appends to short and long histories. Do not assume a pgx tracer counts server-side bytes. Verify purge query shape and candidate eligibility with old, fresh, archived, pinned, and held sessions. Exercise changes concurrent with selection and a dependent deletion failure. Prove no partial deletion on rollback.

The operator runbook must identify the backfill invocation, bounded transaction size, progress and failure reporting, reconciliation query or command, fleet inventory, barrier criteria, backup, and recovery procedure. These are implementation deliverables, not existing APIs. Record the exact migration versions and release identifiers when implemented.
