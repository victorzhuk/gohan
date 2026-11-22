## ADDED Requirements

### Requirement: Postgres session history transition

The Postgres adapter SHALL preserve session history and its public contracts during expansion, backfill, cutover, and retirement. It SHALL NOT retire the legacy representation until all incompatible readers and writers have stopped and the row representation is complete and reconciled. The operator SHALL independently verify fleet compatibility before declaring the migration reader floor.

#### Scenario: Legacy writer during bridge deployment
ID: `stores.pg-history-bridge-skew`
- WHEN a legacy writer appends while a bridge reader and writer serve the same schema
- THEN legacy and bridge readers observe the committed history in order
- AND the transition does not declare the row representation complete

#### Scenario: Backfill interrupted during concurrent bridge writes
ID: `stores.pg-history-backfill-resume`
- WHEN a backfill stops after a committed batch and a bridge writer appends before it resumes
- THEN the resumed backfill preserves every committed envelope and message identity in order
- AND reconciliation detects any gap or mismatch before row-only writes begin

#### Scenario: Retirement floor and fleet barrier
ID: `stores.pg-history-retirement-barrier`
- WHEN the declared reader floor is below the retirement migration's required floor
- THEN the migration refuses without dropping the legacy column
- AND an adequate declaration alone does not establish that incompatible readers and writers have stopped

#### Scenario: Rollback after row-only writes
ID: `stores.pg-history-rollback`
- WHEN an operator restores a legacy binary after row-only writes
- THEN the operator first reconstructs and verifies the legacy representation or restores a consistent backup with subsequent writes accounted for

### Requirement: Postgres bounded session append

After row-only cutover, a Postgres session append SHALL write only the appended message envelopes and session metadata. It SHALL NOT read or rewrite earlier history for an ordinary append. It SHALL preserve version conflicts and atomicity.

#### Scenario: Append to histories of different lengths
ID: `stores.session-append-cost-bounded`
- WHEN the same message is appended to short and long sessions after cutover
- THEN neither append reads or rewrites earlier history
- AND each advances the session version by the number of appended messages

#### Scenario: Concurrent stale append
ID: `stores.pg-row-append-conflict`
- WHEN two writers append with the same expected version
- THEN one commits and the other receives `types.ErrVersionConflict`
- AND the refused append leaves no message or metadata changes

### Requirement: Postgres candidate-scoped session purge

The Postgres adapter SHALL select purge candidates without reading message history. It SHALL lock and recheck current eligibility before deletion. It SHALL preserve ordinary and archived retention, pins, holds, active runs, and transactional dependent deletion.

#### Scenario: Eligibility changes during purge
ID: `stores.purge-reads-candidates-only`
- WHEN a candidate is pinned, held, archived, or appended before purge obtains its session lock
- THEN purge evaluates the current state under that lock
- AND candidate selection does not read message history
- AND purge does not delete a session that is no longer eligible

#### Scenario: Dependent deletion fails
ID: `stores.pg-purge-rollback`
- WHEN a transactional dependent deletion fails during purge
- THEN purge rolls back the session and its transactional dependent deletions

### Requirement: Postgres migration Up markers

The Postgres migrator SHALL reject new migration files without a goose Up marker. It SHALL retain compatibility with the exact immutable historical 00003 file. It SHALL enforce a valid declared reader floor on marked contract migrations.

#### Scenario: Historical and new unmarked migrations
ID: `stores.migration-requires-up-marker`
- WHEN a fresh schema applies the exact historical 00003 file
- THEN migration proceeds past that file
- WHEN a new unmarked migration or an altered unmarked 00003 is applied
- THEN migration fails before executing that file
