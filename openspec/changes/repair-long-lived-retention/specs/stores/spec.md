## MODIFIED Requirements

### Requirement: Retention and legal hold

Retention MUST be one `RetentionPolicy` per stack (`agent.WithRetention`; default 90 days / 180 days / 2 years), overridable per tenant through the optional `RetentionSource`. The stack MUST expose the `Stack.Maintain` entry point the *Retention tiers* contract names: it drives the tier sweep through `stores.Sweep`, expires eligible events under each tenant’s retention policy and legal holds, evicts finished run records, and calls `postgres.Maintain` where the PostgreSQL stores are configured.

#### Scenario: purge by tier
ID: `stores.retention-purge-by-tier`
- WHEN a tenant's policy is `{Conversation: 30d, Working: 60d, Audit: 1y}` and `Maintain` runs over a session idle 40 days with notes written 40 days ago
- THEN the session's messages, events, outputs, checkpoints, journal, feedback and redaction map are gone, the notes remain, the audit records remain, and the `purge` audit record carries the counts

#### Scenario: zero retention deletes at finish
ID: `stores.retention-zero-deletes-at-finish`
- WHEN a flow built with `agent.Ephemeral()` finishes a run
- THEN no message, event, output or checkpoint of the session remains, the run's audit records remain with checksums, and a `Send` on the session starts from an empty history

#### Scenario: hold blocks delete and purge
ID: `stores.hold-blocks-delete-and-purge`
- WHEN a session has `Hold: "case-42"`, is 400 days idle, and `DeleteSession` then `Maintain` run
- THEN `DeleteSession` returns `ErrSessionHeld`, `Maintain` leaves the session intact with `Held: 1`, and `gohan.retention.held` is 1

#### Scenario: purge audited
ID: `stores.purge-audited`
- WHEN `Maintain` purges twelve sessions of tenant `t1`
- THEN one audit record `purge` for `t1` names the tenant, the policy in force and the per-store counts, and no content

#### Scenario: maintain covers runs and events
ID: `stores.maintain-covers-runs-and-events`
- WHEN `Stack.Maintain` runs over a tenant whose finished runs and events are older than the Conversation cutoff
- THEN the tier sweep, event expiry and finished-run eviction each run under the tenant's policy, `postgres.Maintain` runs partition upkeep whose drop cutoff no tenant policy can contradict, and the `purge` audit record carries the counts

#### Scenario: maintenance respects tenant cutoffs and holds
ID: `stores.maintain-isolates-retention`
- WHEN two tenants retain conversations for 30 and 90 days and each has a finished run idle for 40 days
- AND the first tenant has another such run in a session under legal hold, another in a pinned session, another in a session with a live-lease run, and another in a suspended session whose checkpoint `ExpiresAt` has passed
- THEN maintenance expires only the first tenant's unheld, unpinned runs in aging sessions, including the expired-checkpoint suspended one, with their aliases and events
- AND the held, pinned and live-lease runs keep their records, aliases, events and pending notices, and the second tenant's run is untouched

### Requirement: Session deletion

Stores.DeleteSession MUST remove the session and dependents, retaining checksum-only audit records. For sessions in Deleted, use EraseSessionDependents on each SessionErasureDependent. Otherwise use DeleteSessionDependents. Ordinary delete and purge MUST write no erasure record and remove run events and pending notices. Refusals cover the session and every linked descendant before any removal. PostgreSQL removes them in the session-delete transaction.

#### Scenario: run erasure record
ID: `stores.run-erasure-record`
- WHEN a built-in run store erases a session with several runs and the driver completes some reported run IDs
- THEN the first call reports every run, and a later call reports the remaining IDs but not the completed IDs

#### Scenario: erasure cascade records runs
ID: `stores.erasure-cascade-records-runs`
- WHEN a PostgreSQL or memory session log erases a session with a registered PostgreSQL run dependent
- THEN the removed runs are recorded with their removal, and an ordinary delete or purge records nothing

#### Scenario: delete cascades
ID: `stores.delete-cascades`
- WHEN `Stores.DeleteSession` is called for a session with checkpoints, journal entries, outputs, notes and events
- THEN the session, its child and shadow sessions, and every dependent record are removed from all stores; audit records remain with content checksums only; a session under a hold fails with `ErrSessionHeld` first, and otherwise a live lease makes the call fail with `ErrRunActive`

#### Scenario: cascade refuses on a protected descendant
ID: `stores.cascade-refuses-on-descendant`
- WHEN `DeleteSession` targets a session whose child is under a legal hold, and a second call targets a session whose shadow holds a live lease
- THEN each call fails with the descendant's refusal error before removing anything, and both parents keep their runs, events and pending notices
- WHEN `Purge` walks a candidate whose descendant is under a legal hold
- THEN the whole subtree is skipped and only unblocked candidates are purged

#### Scenario: purge cascades to events
ID: `stores.purge-cascades-events`
- WHEN `Purge` removes an eligible session whose runs hold events, in the memory store and in PostgreSQL
- THEN the events of every removed run are gone from the event log and a later `Read` for those runs yields nothing
- WHEN a PostgreSQL dependent deletion fails after the run rows are removed
- THEN the transaction rolls back and the session, its runs, events and notices all remain

#### Scenario: notices purged with the session
ID: `stores.notices-purged-with-session`
- WHEN a session with pending unacknowledged run notices is deleted or purged, in the memory store and in PostgreSQL
- THEN those notices are gone and a later `Notices` claim never returns their ids
- WHEN one notice was claimed by a dispatcher whose claim has not expired
- THEN the commit removes it anyway and it never returns to pending after the claim expires

## ADDED Requirements

### Requirement: Maintenance aging and partition upkeep

Maintenance age MUST follow the *Retention tiers* rules on each store's own clock: conversation-tier age is the store clock minus `SessionMeta.LastActivity`, and a record is eligible exactly when its age reaches the tier cutoff. A finished run's evictability MUST be its session's aging state, never a per-run clock, and a legal hold MUST keep a session's runs, aliases, events and notices. `postgres.Maintain` MUST drop a partition only when no row in it is protected by any tenant's policy or hold.

#### Scenario: partition upkeep never drops protected rows
ID: `stores.maintain-partition-upkeep-tenant-safe`
- WHEN one physical partition holds rows of a 30-day tenant, a 2-year tenant and a session under legal hold, all older than the 30-day cutoff
- THEN the sweep deletes only the rows whose own session is eligible, and partition upkeep keeps the partition while a protected row remains in it

### Requirement: Finished run and event eviction

Eviction pairs the run store and the event log and MUST skip the pair whole when either the optional eviction surface or `EventEraser` is missing. Supporting stores MUST evict eligible terminal runs and their aliases under the tenant's Conversation cutoff and MUST recheck eligibility at mutation. Event-cleanup ids MUST stay recoverable until cleanup is confirmed, so a failed cleanup is retryable. Evicted runs lose their pending notices and all run-owned event state.

#### Scenario: finished runs evicted
ID: `stores.maintain-evicts-finished-runs`
- WHEN the sweep runs over finished runs older than the Conversation cutoff
- THEN their run records, operation-index aliases and still-pending notices are gone, `ByOperation` returns `ErrRunNotFound`, and the event log holds no window, sequence entry or compaction fingerprint for them

#### Scenario: live run sequence survives expiry
ID: `stores.expire-keeps-live-run-sequence`
- WHEN `Expire` drops the old events of a run that still exists and the run appends again
- THEN the new event's `Seq` follows the run's last assigned sequence and a `Read` at a cursor below the next sequence is refused with `ErrStaleCursor`
- AND an evicted finished run's sequence entry and compaction fingerprints are forgotten with its window

#### Scenario: eviction rechecks eligibility at mutation
ID: `stores.eviction-rechecks-at-mutation`
- WHEN a run passes sweep selection and then gains a legal hold, a live lease or fresh activity before its deletion
- THEN the mutation-time recheck skips it and its record, alias, events and notices remain readable

#### Scenario: failed event cleanup stays retryable
ID: `stores.eviction-requires-event-cleanup`
- WHEN the run store supports eviction but the event log lacks `EventEraser`
- THEN the pair is skipped whole and the runs stay in place
- WHEN event cleanup fails after the run records are removed
- THEN the evicted ids stay recoverable, a later `Maintain` completes the cleanup, and no event of the evicted runs survives the retry

#### Scenario: eviction bounds notices and aliases under churn
ID: `stores.eviction-bounds-notices-and-aliases`
- WHEN one continuously active session accumulates finished runs past the cutoff across bounded fake-clock churn with no dispatcher acking
- THEN each `Maintain` removes the evicted runs' pending notices and aliases
- AND the session's retained notice and alias counts stay bounded by the runs inside the cutoff, not by the number of runs ever started
