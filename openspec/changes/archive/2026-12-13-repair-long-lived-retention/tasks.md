## 1. Maintenance entry point

- [x] 1.1 Implement `Stack.Maintain`: wire the built stores into `stores.Sweep` with tenant discovery, the stack default policy and `RetentionSource` overrides; expire only events eligible under their owning tenant's cutoff and legal holds; skip stores without the optional eviction, `EventEraser` and backend-maintenance surfaces; call `postgres.Maintain` where the PostgreSQL stores are configured; return the sweep's counts and propagate the first store error wrapped. Cron wiring stays out of scope; the host owns when `Maintain` runs. Prove with `stores.maintain-covers-runs-and-events`, `stores.maintain-isolates-retention` and `stores.maintain-partition-upkeep-tenant-safe`. Correct the stale `Stack.Maintain` reference in `core/stores/retention.go:84` now that the entry point exists.
- [x] 1.2 Add the changelog entry under [Unreleased].

## 2. Finished run and event eviction

- [x] 2.1 Evict terminal memory run records past the Conversation cutoff with their operation-index aliases and still-pending notices through the optional eviction surface (`stores.maintain-evicts-finished-runs`, `stores.eviction-bounds-notices-and-aliases`). Recheck eligibility at mutation so a run protected between selection and deletion survives (`stores.eviction-rechecks-at-mutation`). Skip the eviction/`EventEraser` pair whole and keep evicted ids recoverable until cleanup is confirmed, so a later `Maintain` retries a failed cleanup (`stores.eviction-requires-event-cleanup`). Forget the evicted runs' event-log windows, per-run sequence entries and compaction fingerprints while a run that still exists keeps increasing `Seq` across `Expire` (`stores.expire-keeps-live-run-sequence`).

## 3. Ordinary cascade completion

- [x] 3.1 Remove run events and pending notices on ordinary `Delete` and `Purge` in the memory store, and add `event_record` deletion to the PostgreSQL session-delete transaction that already removes the singular `run_notice` rows (`stores.purge-cascades-events`, `stores.notices-purged-with-session`). Cover the session and every child and shadow descendant with the hold and live-lease refusal checks before any removal (`stores.cascade-refuses-on-descendant`). Remove the consumed row "Remove events during ordinary session cascades" from `docs/backlog.md`.

## 4. Stack close

- [x] 4.1 Add `Stack.Close`: refuse while runs are in flight or after `ErrShutdownIncomplete`, release the stack-keyed in-flight and shutdown registries only after a `Shutdown` that returned nil, and never recreate an entry afterwards; a successful `Shutdown` keeps releasing the in-flight registry (`runtime.close-releases-stack-state`, `runtime.close-refuses-incomplete`).

## 5. Conversation tracking hygiene

- [x] 5.1 Release the per-session title claim when the title is written, refused or generation fails, and make the generated write conditional on an empty unlocked title (`flow.title-claim-released`; `flow.title-locked-by-rename` covers a rename that commits during generation). Drop a run-end marker once no attacher can wait on the run and resolve a late attach's terminal outcome from durable state for cursors before, at and past the terminal event (`flow.run-end-marker-released`). Untrack the session when the input append fails after the run started, keeping admission governed by the durable lease (`flow.send-input-failure-untracks`).

## 6. Shared preset bulkhead

- [x] 6.1 Create the bulkhead registry once per preset value in `limitsPreset` and reuse it in `Preset.Options`, so builds and copies over one preset value share the `MaxInFlight` bound per profile and credential while a separately constructed preset owns its own (`model.bulkhead-shared-across-presets`).

## 7. Spec sync and gates

- [x] 7.1 Register the new scenario IDs in `openspec/scenarios.json` and regenerate `docs/design/types.md` with `task spec:types`.
- [x] 7.2 Run `task lint`, `task spec` and `task test` (`-short`). Run the PostgreSQL store conformance lane and the race detector over the touched packages.

## 8. Carried regression witnesses

- [x] 8.1 Keep the retention scenarios green under the `Maintain` wiring: `stores.retention-purge-by-tier`, `stores.retention-zero-deletes-at-finish`, `stores.hold-blocks-delete-and-purge`, `stores.purge-audited`.
- [x] 8.2 Keep the deletion and erasure scenarios green under the cascade change: `stores.delete-cascades`, `stores.run-erasure-record`, `stores.erasure-cascade-records-runs`.
- [x] 8.3 Keep the shutdown scenarios green under `Close`: `runtime.shutdown-rejects-new`, `runtime.shutdown-preempts-at-safe-point`, `runtime.shutdown-side-effect-completes`, `runtime.shutdown-partial-model-call-dropped`, `runtime.preempted-resume-continue`, `runtime.shutdown-grace-exhausted`.
- [x] 8.4 Keep the bulkhead scenarios green under the shared registry: `model.bulkhead-stream-lifetime`, `model.bulkhead-fallback-isolation`, `model.bulkhead-cancelled-queue`, `model.bulkhead-retry-readmission`, `model.bulkhead-hedge-admission`.

## 9. Retention and replay follow-up

- [x] 9.1 Exercise `working-state.notes-follow-working-retention` through `Stack.Maintain` with real stores. Verify the last successful write sets the cutoff, conversation expiry preserves notes, holds stay tenant-scoped after session ID reuse and explicit erasure reaches orphaned notes.
- [x] 9.2 Verify migration 12 on a disposable PostgreSQL database. Check existing rows receive the migration timestamp, older writers renew it, stale writes fail and the rollback restores the old schema. Keep session history retirement outside the embedded migrations.
- [x] 9.3 Exercise overlapping sends and same-ID resumes under the race detector. Verify late attachment and keyed retries stop at the run boundary after feedback is recorded.
- [x] 9.4 Run two Redis expiry passes over a paginated run. The first must preserve its surviving events and index entry. The second must remove both once the remaining events expire.
- [x] 9.5 Require `task lint`, `task test` and `task spec` with Docker and the disposable engines before closing this follow-up.
- [x] 9.6 Verify tenant-specific Working retention and the store TTL for subject memory. Preserve fresh entries and versions, and count each expired entry once.
- [x] 9.7 Check standalone PostgreSQL builds, full-tag test compilation and migration 12 with the published root.
- [x] 9.8 Verify integrated maintenance again after publishing the root with Working retention.

## Evidence

- Root `v0.4.8` published at `54604ded7119e1bb4130b7c767f5892f622eef51` on 2026-12-13 after `ci.yml` run `49115926689` passed all six required jobs (`spec` with `missing_in_scope=0`, `failed_legs=0`, `lint`, `test`, `security`, `api-check`, `release-verify`) and `release.yml` run `49117012410` succeeded. Public Go proxy `proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.8.info` matches the commit and a fresh `GOWORK=off` consumer installed `github.com/victorzhuk/gohan/core@v0.4.8`.
- `adapter/postgres` pinned `github.com/victorzhuk/gohan v0.4.8` (`go mod tidy -diff` clean). Standalone `GOWORK=off go -C adapter/postgres test -tags full -count=1 -timeout 8m -p 2 -parallel 2 -v -run '^(TestNotesRetention|TestNotesRetentionMigration|TestRetainedNotesSessionReuse|TestMaintain|TestRetention|TestSessionPurgeEligibility|TestPurgeWritesNoRecord)$' .` passed against PostgreSQL 16 (all 7 suites green).
