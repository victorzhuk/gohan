# Tasks

## 1. Contracts and decisions

- [x] 1.1 Add the changelog entry under [Unreleased].

## 2. Driver invariants

- [x] 2.1 Share equivalent history append handling in `core/{drive_turn,drive_model_journal,lifecycle_history,foreign_conversation}.go`. Adopt each store-returned version and preserve compaction append and replay.
- [x] 2.2 Preserve execution, persistence, gate, replay and reservation order while simplifying the affected turn paths.

## 4. Constructors and recovery

- [x] 4.1 Share native preparation while preserving fresh and resumed ledger initialization and constructor refusal.
- [x] 4.2 Preserve fresh and resumed foreign bookkeeping and run-integrity continuation behavior.
- [x] 4.3 Share equivalent recovery redrive paths while preserving all abandonment routes and stop reasons.

## 5. Files and previews

- [x] 5.1 Remove package-only `core/resume_validation.go` and retain its test.
- [x] 5.2 Simplify preview delta accumulation without changing emitted event identity, order or coalescing.
- [x] 5.3 Retain `MemorySessionLog` history messages and preserve fork cut, IDs, origins, owner, version, metadata counts, raw isolation and corrupt-record behavior.

## 6. Regression witnesses

- [x] 6.1 Preserve existing `stores.append-conflict` in `core/stores`: a stale expected version refuses the append. Preserve `core/stores/session_test.go`. Add a driver witness with a store returning a non-incremental version. Assert the next append uses that returned version.
- [x] 6.2 Preserve `recovery.headless-recovery-impossible` in `core/recover_test.go` for the missing-backend route. Add branch-specific witnesses for replay-state and recovery-context failures in both consumed-checkpoint and reclaimed-run paths. Cover abandonment from missing checkpoint store, receipt recording, chained decision, journal reconciliation and workspace restore. Assert each route preserves its failure and stop reason.
- [x] 6.3 Preserve `streams.tool-args-delta-coalesced-in-log` in `core/stream_previews_test.go`. Preserve `stores.fork-prefix` in `core/stores/session_fork_test.go`.
- [x] 6.4 Re-exercise `runtime.suspended-batch-encode-error-surfaces`, `runtime.foreign-done-reports-cost`, `flow.native-constructor-refuses-foreign` and `recovery.abandoned-run-records-stop-reason` from packet 26. Preserve `core/foreign_run_construction_test.go`, `core/native_resume_recovery_test.go` and `core/compaction_public_path_test.go`. Preserve fresh foreign ledger binding in `core/stream_lifetime.go` and preview behavior in `core/stream_previews.go`.
- [x] 6.5 Run targeted core and store checks and affected race checks. Benchmark only retained performance claims against a scoped baseline. Keep all existing scenario bindings.
