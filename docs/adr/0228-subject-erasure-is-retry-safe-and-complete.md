# ADR-0228: Subject erasure is retry-safe and complete

Status: accepted · Origin: v0.4.2 final review (2026-11-30)

## Decision

The session log records every removed session and its history blob references under the same lock or transaction as removal. The driver completes the session IDs whose ID-keyed stores all succeeded. A retry receives unfinished IDs again. A grant store without erasure support refuses the operation before removal. Redaction maps use a batch operation, blob references are sorted and compacted, and the report counts grants. The memory grant store prunes expired grants on the next put or lookup.

The built-in run stores record each run ID under its session when subject erasure removes the run. PostgreSQL records the ID in the deletion statement. `EraseSessions` reports pending IDs again until `CompleteRunErasure` clears exactly the IDs one driver call released to the event log. A cascading session log uses `SessionErasureDependent` for sessions named by the erasure and `DeleteSessionDependents` for other removed sessions. Ordinary delete, purge and reaping do not write run erasure records.

## Context and evidence

Session removal previously preceded erasure of ID-keyed records. A later failure lost the IDs needed for a retry. The index-based history scan also missed archived sessions.

## Consequences

A retry removes records left by an interrupted call and counts the earlier sessions again. It requires a binary that writes the records. The event retry guarantee covers built-in PostgreSQL and memory pairings, including a memory session log with a registered PostgreSQL run dependent. Memory records last only for the process lifetime. A run started after run deletion and a cascade-only session outside the erasure's `Deleted` set are not covered. Session completion is keyed by session ID and can clear a newer record for a recreated session. Run completion is keyed by run ID and preserves later captured IDs.

Migration 00011 adds `session_erased` and `run_erased`. The staged history-retire migration moves to 00012 with reader floor 12.
