# Proposal

## Why

Long-lived processes grow without bound. Finished runs accumulate in the memory runs store, the notice outbox shrinks only when a dispatcher acks, `EventLog.Expire` has no caller and the event log's per-run sequence map never shrinks, and ordinary session `Delete`/`Purge` cascades leave run events behind (recorded in `docs/backlog.md`). Process state leaks too: the stack-keyed shutdown registries are never freed, conversation run-end markers and title claims are never released, a failed input append leaves a stale live entry, and `Preset.Options` builds a fresh bulkhead registry per call so the `MaxInFlight` bound is per-call instead of shared.

## What Changes

- Implement the `Stack.Maintain` entry point the `stores` retention contract already names: tier sweep, tenant- and hold-aware expiry of events and finished runs and `postgres.Maintain`.
- Evict terminal run records past the Conversation cutoff with their operation-index aliases; forget the evicted runs' event-log windows and sequence state while live runs keep increasing `Seq`.
- Extend ordinary `Delete` and `Purge` cascades to run events and pending notices, in memory and inside the PostgreSQL session-delete transaction; consume the backlog row.
- Add `Stack.Close` releasing the stack-keyed in-flight and shutdown registries.
- Release conversation run-end markers and title claims, and untrack a session whose input append fails.
- Create the preset bulkhead registry once per preset value and reuse it in `Preset.Options`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `stores`: maintenance coverage, finished-run and event eviction, cascade completion.
- `runtime`: stack-keyed process state release on `Close`.
- `flow`: conversation run-end markers, title claims and input-failure untracking.
- `model`: the preset bulkhead shares one bound per endpoint.

## Impact

No port method changes. `Stack` grows `Maintain` and `Close`; handles may grow under `docs/design/compatibility.md`. The run-eviction surface is an optional interface; stores without it are skipped. The change consumes the `docs/backlog.md` row "Remove events during ordinary session cascades". ADR-0241 records the spec edits.
