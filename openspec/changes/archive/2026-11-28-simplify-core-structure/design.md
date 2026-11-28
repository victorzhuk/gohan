# Design

## Driver invariants

Share repeated append handling in `drive_turn.go`, `drive_model_journal.go`, `lifecycle_history.go` and `foreign_conversation.go` where their semantics match. Each caller adopts the version returned by the store. Preserve append order, errors, and message write-back. Keep compaction append and replay intact.

## Turn and preview paths

Preserve gate, executor, accounting and replay behavior. Accumulate preview deltas without changing event identity, ordering or coalescing.

## Constructors and recovery

Share native run preparation without merging fresh and resumed ledger initialization. Preserve separate fresh and resumed foreign bookkeeping. Share recovery redrive only where backend selection, checkpoint adoption, state transitions and every abandonment route remain unchanged.

The run-integrity packet owns continuation and resume repairs. Its handoff includes `core/drive_turn.go`, `core/stream_lifetime.go`, `core/foreign_conversation.go`, `core/native_conversation.go`, `core/preemption.go` and `core/recover.go`. Preserve fresh foreign ledger binding in `core/stream_lifetime.go`. Separately preserve preview behavior in `core/stream_previews.go`. Re-exercise the original continuation, foreign accounting, native constructor refusal and abandonment tests.

## Files and history

Remove package-only `core/resume_validation.go` and retain its test.

Retain `MemorySessionLog`'s `hist.Messages`. `Fork` uses it to find the cut by message ID and clone the prefix. Preserve IDs, origins, owner, fork version, metadata counts, raw-record isolation and corrupt-record behavior.

Do not change `WithStreamBuffer`, sunset handling, checkpoint names or public contracts in this packet.

## Verification

Run targeted core and store regression tests for the changed paths. Run race checks for affected concurrent paths. Use a scoped before-and-after benchmark only when claiming a performance improvement. Preserve existing scenario bindings. This packet registers no scenarios.
