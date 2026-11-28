# ADR-0213: Postgres session history moves to ordered rows across releases

Date: 2026-11-22
Status: Accepted (repair-postgres-storage-bounds)

## Context

`adapter/postgres` stores a session's whole message array in one JSONB
`session_record.history` column. Every append rewrites that array, purge
loads it to decide retention, and metadata and listing reads decoded it
even though neither returns messages. Append cost therefore grows with
history length, and the maintenance paths carry the same transfer.

Migration `00003_checkpoint_input_bytea.sql` predates the goose markers and
the reader-floor contract. Its bytes are part of applied migration history,
so a strict marker check must admit that exact file and refuse every other
unmarked file.

A single release cannot move the representation safely: old writers append
without rows, old readers ignore rows, and a contracted schema is applied
by `TargetVersion=0` at head. Retirement must wait for a fleet barrier and
a later release.

## Decision

- **Expansion.** Migration `00010` creates `session_message` keyed by
  `(session_id, ordinal)`, a per-session backfill progress table and a
  cutover barrier table. It leaves `session_record.history` and every old
  binary compatible. `Migrate` never runs a corpus backfill.
- **Bridge.** A bridge release writes the legacy array and the ordered rows
  in the same transaction under the existing session row lock. Legacy
  history remains authoritative for reads. Creation, `Append`,
  `AppendCompaction` and deletion participate. The adapter has no fork surface,
  so a fork request is refused as before.
  A bridge write cannot declare row completeness while a legacy-only writer
  may still append.
- **Backfill.** After an operator drains every legacy-only writer, a
  resumable command resets each incomplete session's rows under its lock,
  then copies bounded ordinal ranges in bounded committed transactions.
  Progress is durable per session. Reset finishes before copying starts, so
  a retry never erases copied rows. Every insert compares an existing
  envelope and fails on divergence. Empty sessions carry an explicit
  completion state.
- **Cutover.** The row-capable release reads rows and session metadata from
  one repeatable-read snapshot. Row-only writes verify a durable cutover
  barrier before the first write. The barrier is written only after
  reconciliation of every session against legacy length, version, ordered
  envelopes and metadata, and after the operator declares that incompatible
  readers and writers have stopped. A declaration alone never proves fleet
  membership.
- **Retirement.** The drop migration is staged outside the embedded head and
  carries a `+gohan contract after-reader` floor. A later release promotes
  it only after proving row completeness and process compatibility.
  Downgrade after row-only writes requires reconstructing and verifying the
  legacy array from rows, or restoring a consistent backup with later writes
  accounted for.
- **Migration guard.** Every new migration file requires a goose Up marker
  before execution. The only exception is the exact historical `00003`
  file, admitted by version and SHA-256. An absent contraction marker is a
  review failure, not a SQL property the parser can infer.
- **Candidate-scoped purge.** Purge selects candidates from session metadata
  and `LastActivity`, locks each row, and rechecks archive state, activity,
  pin and hold under that lock. Message history is never read for candidate
  selection.

## Consequences

- Append after cutover writes only the new ordinals and session metadata.
- The transition needs distinct expand, bridge, backfill, cutover and
  retirement releases; retirement cannot ship with expansion.
- An interrupted backfill is resumable and every committed batch is
  accounted for. A failed reconciliation blocks cutover.
- Old binaries remain correct through the bridge release. After row-only
  writes they no longer see later messages, so resuming them requires
  reconstruction and reconciliation or a consistent restore.
- `session_message` rows and progress rows follow the session delete
  cascade.

## References

- `openspec/changes/archive/2026-11-25-repair-postgres-storage-bounds`
- [ADR-0133](0133-stores-capability-freeze.md) - store ports and compatibility.
- [ADR-0205](0205-declarations-sync-with-shipped-ports.md) - port method-set checks.
- `adapter/postgres/migrations/00003_checkpoint_input_bytea.sql` - immutable
  historical file.