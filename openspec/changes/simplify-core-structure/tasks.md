# Tasks

## 1. Contracts and decisions

- [ ] 1.1 Add the changelog entry under [Unreleased].

## 2. Driver invariants

- [ ] 2.1 Share equivalent history append handling in `core/{drive_turn,drive_model_journal,lifecycle_history,foreign_conversation}.go`. Adopt each store-returned version and preserve compaction append and replay.
- [ ] 2.2 Preserve execution, persistence, gate, replay and reservation order while simplifying the affected turn paths.

## 4. Constructors and recovery

- [ ] 4.1 Share native preparation while preserving fresh and resumed ledger initialization and constructor refusal.
- [ ] 4.2 Preserve fresh and resumed foreign bookkeeping and run-integrity continuation behavior.
- [ ] 4.3 Share equivalent recovery redrive paths while preserving all abandonment routes and stop reasons.

## 5. Files and previews

- [ ] 5.1 Remove package-only `core/resume_validation.go` and retain its test.
- [ ] 5.2 Simplify preview delta accumulation without changing emitted event identity, order or coalescing.
- [ ] 5.3 Retain `MemorySessionLog` history messages and preserve fork cut, IDs, origins, owner, version, metadata counts, raw isolation and corrupt-record behavior.

## 6. Regression witnesses

- [ ] 6.1 Preserve existing `stores.append-conflict` in `core/stores`: a stale expected version refuses the append. Preserve `core/stores/session_test.go`. Add a driver witness with a store returning a non-incremental version. Assert the next append uses that returned version.
- [ ] 6.2 Preserve `recovery.headless-recovery-impossible` in `core/recover_test.go` for the missing-backend route. Add branch-specific witnesses for replay-state and recovery-context failures in both consumed-checkpoint and reclaimed-run paths. Cover abandonment from missing checkpoint store, receipt recording, chained decision, journal reconciliation and workspace restore. Assert each route preserves its failure and stop reason.
- [ ] 6.3 Preserve `streams.tool-args-delta-coalesced-in-log` in `core/stream_previews_test.go`. Preserve `stores.fork-prefix` in `core/stores/session_fork_test.go`.
- [ ] 6.4 Re-exercise `runtime.suspended-batch-encode-error-surfaces`, `runtime.foreign-done-reports-cost`, `flow.native-constructor-refuses-foreign` and `recovery.abandoned-run-records-stop-reason` from packet 26. Preserve `core/foreign_run_construction_test.go`, `core/native_resume_recovery_test.go` and `core/compaction_public_path_test.go`. Preserve fresh foreign ledger binding in `core/stream_lifetime.go` and preview behavior in `core/stream_previews.go`.
- [ ] 6.5 Run targeted core and store checks and affected race checks. Benchmark only retained performance claims against a scoped baseline. Keep all existing scenario bindings.
