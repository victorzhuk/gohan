## MODIFIED Requirements

### Requirement: Title lock and inheritance

Generation MUST skip locked or titled sessions, lock generated titles and release the claim on success, refusal or failure. The generated write is conditional on an empty unlocked title, so a rename during generation wins; a refused write releases the claim. A rename wins. Each session is titled at most once; competing attempts serialize on the claim. A fork inherits its parent's title with the suffix `(edited)` and is never retitled. Until titled, the index holds an empty Title.

#### Scenario: title locked by rename
ID: `flow.title-locked-by-rename`
- WHEN the owner renames a session and later runs complete
- THEN no title run is started and the user's title stays
- WHEN a rename commits while a title run for the session is generating
- THEN the conditional generated write refuses and the user's title stays

#### Scenario: title claim released
ID: `flow.title-claim-released`
- WHEN the title generation run for a session completes or fails
- THEN the session's claim entry is released and a conversation serving many sessions retains no per-session claim state
- WHEN the generated write is refused or fails
- THEN the claim is still released and a later run of the same session may attempt the title again

## ADDED Requirements

### Requirement: Conversation run tracking

A conversation MUST NOT retain per-run or per-session tracking entries beyond their use: the run-end marker is dropped once no attacher can still wait on the run, and a failed input append clears the session's live entry before the error returns. Untracking is local hygiene; admission follows the durable run lease. After the marker is dropped, a later attach resolves the terminal outcome from durable state instead of waiting.

#### Scenario: run-end marker released
ID: `flow.run-end-marker-released`
- WHEN a run's last event is delivered and every attacher has stopped
- THEN the run's end marker is dropped and a later attach replays the terminal state from the store
- WHEN a late attach arrives with a cursor before, at or past the terminal event after the marker is dropped
- THEN the attach resolves the terminal outcome from durable state and returns instead of waiting

#### Scenario: failed input append untracks
ID: `flow.send-input-failure-untracks`
- WHEN the input append of a `Send` fails after the run started and the failed run finalizes
- THEN the session's live entry is cleared and a later `Send` starts a fresh run instead of returning `ErrRunActive`
- WHEN the append and the terminal finalization both fail
- THEN the live entry is still cleared and the next `Send` returns `ErrRunActive` until the durable lease expires or `Recover` reclaims it
