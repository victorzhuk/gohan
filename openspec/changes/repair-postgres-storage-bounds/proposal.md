# Proposal

## Why

The Postgres session store rewrites the full history on append and loads every history during purge. `adapter/postgres/session.go` also reads history for session metadata and listing pages.

Migration 00003 has no goose markers or reader-floor marker. Applied migration history must remain byte-stable. A strict marker check must still permit that exact historical file on a fresh install.

## What Changes

- Expand the schema for ordered message rows. Ship a bridge release that preserves legacy reads and writes during rolling skew. Backfill only after legacy-only writers stop.
- Switch to bounded row-based append only after reconciliation and fleet barriers. Retire the legacy column in a later release after all incompatible readers and writers stop.
- Select purge candidates by their actual retention rules without reading history. Serialize and recheck eligibility before deletion.
- Reject new unmarked migrations while accepting the exact immutable 00003. Document its historical skew risk without prescribing an unsafe live conversion.
- Record the storage and deployment decisions in an ADR. Bind concrete scenarios to tests that execute the relevant Postgres lane.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `stores` — add Postgres-specific requirements for bounded append, safe representation transitions, candidate-only purge, and migration marker validation.

The port method set remains unchanged. The spec delta adds narrowly scoped requirements.

## Impact

`adapter/postgres/{session.go,migrate.go,migrations/}`, its operational command and tests, `testkit/storetest`, the stores spec and scenario registry, adapter runbook, ADR, generated type index, and changelog.

The deployment needs separate expand, bridge, cutover, and retirement stages. Retirement is a later release, not an immediately applicable migration in the expand release.
