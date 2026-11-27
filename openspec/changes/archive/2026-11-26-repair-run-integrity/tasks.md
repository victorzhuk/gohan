# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the runtime, recovery, subflows, flow and context deltas. Update the Native resume-strategy paragraph in the main `runtime` Contract and rule 3 in the main `subflows` Contract. Register only the nine new IDs in section 5 with origin `repair-run-integrity`. Bind each ID once to its named owner.
- [x] 1.2 Record the decisions in ADR-0214. Regenerate docs/design/types.md with task spec:types.

## 2. Suspension and resume

- [x] 2.1 In `core/resume.go`, unwrap `*preemptableRT` from `core/preemption.go` and `foreignAccountingRuntime` from `core/foreign_accounting.go` for suspension-time reporters. Resolve the effective runtime for `env.Run.DefinitionVersion` through `definitionRuntime` before `ConsumeIf`. Use it for version, flow kind and optional backend decoding. Refuse a missing pinned definition before consumption. Keep external runtimes without a decoder version-only. Add side-effect-free decoders to Eino, ADK and both graph runtimes. Reuse each agent decoder in restore. Preserve native empty/empty compatibility without consulting a decoder.
- [x] 2.2 Make continuation encoding failure terminal at every suspension dispatcher. Wrap only the encode error. Keep the suspension reason in diagnostic text without its token or payload. Verify `errors.AsType[*types.SuspendError]` is false and `errors.Is` reaches the encode cause. Preserve the `types.ErrCheckpointIncompatible` mapping to `CodeCheckpointIncompat` and HTTP 409. Inject the encoder per instance or batch at the `batchEffect` call, not through a package-global hook. Test the lifecycle and a nested sub-flow: the failing level releases its lease and creates no token, checkpoint or suspension event. The parent receives an ordinary failed result and creates no parent token. Preserve any pre-existing child token. Guard `report.Suspend` and encode final taints once.

## 3. Foreign and constructor accounting

- [x] 3.1 Bind the fresh foreign-run ledger and preserve history version in `core/stream_lifetime.go`.
- [x] 3.2 Refuse foreign registrations in both constructors in `core/native_conversation.go`.

## 4. Recovery, sub-flow, compaction

- [x] 4.1 Share `finishRun` between `finishStore` and `abandonRun` in `core/lifecycle_terminal.go` and `core/recover.go`.
- [x] 4.2 Pass the child session ID to `startLeaseHeartbeat`. Record exactly one dropped write per failed renewal using `lease.RunID`. Preserve successful lease updates.
- [x] 4.3 Refuse opaque or unregistered children without `WithChildEffect`. Preserve the known `ReadOnly` floor for registered children with no tools. Reject an explicit effect below a known floor. Update affected opaque fixtures.
- [x] 4.4 Reconcile publications in `core/compaction_stage.go`, `core/drive_turn.go` and `core/foreign_conversation.go`. Validate every loaded payload before consulting the per-run memo. Reject changed checksums and same-ID conflicts. Retry partial sink failures idempotently and reset the memo on recovery.
- [x] 4.5 Wrap `persistAskResult` append failures in `core/drive_turn.go` with operation context and preserve the underlying error.

## 5. Scenario ownership and witnesses

Each new ID below has one owner: `./core` (package `gohan`). Add the named behavior witness under that package.

| New scenario ID | Targeted witness |
| --- | --- |
| `runtime.foreign-checkpoint-records-backend-version` | Suspend a foreign run through both production wrapper layers and inspect the stored version. |
| `runtime.foreign-resume-same-version-native` | Exercise `TestResumePlanWiring` through real conversation resume: matching nonempty versions with valid and empty bytes, native empty/empty without decoder, legacy-to-versioned, version mismatch, malformed backend, wrong inner version and corrupt envelope. Check a pinned definition whose runtime differs from the prototype and an external runtime without a decoder. Assert native, replay with one counter increment, or graph refusal. For every graph refusal, assert `Peek` succeeds, the run retains its suspended token, the empty event log stays empty and the counter is zero. For version or backend mismatch, retry the same token with a matching decoder, assert one consumption, then assert `ErrTokenConsumed`. Correct corrupt envelope data before retry. Add ordinary Eino and ADK agent and graph regressions through conversation resume. |
| `runtime.foreign-done-reports-cost` | Spend cost and sandbox seconds in a fresh foreign run and compare terminal values with tree totals. Preserve resumed accounting. |
| `runtime.suspended-batch-encode-error-surfaces` | Inject encoder failure per instance or batch. Assert the encode cause unwraps, the suspension reason appears only in safe diagnostics, and the error does not match `*types.SuspendError`. Assert the documented checkpoint-incompatible problem mapping, failed run, released lease and no new token, checkpoint or suspension event. Exercise nested dispatch and assert an ordinary parent failure without a new parent token. |
| `flow.native-constructor-refuses-foreign` | Call both native constructors with a foreign registration and assert refusal. |
| `recovery.abandoned-run-records-stop-reason` | Abandon a run with a reason-recording runs store and assert `Failed` and `StopFailed`. |
| `subflows.heartbeat-failure-recorded` | Fail successive renewals and assert one dropped write per attempt with child identity. Assert successful renewal updates the lease. |
| `subflows.opaque-child-requires-effect` | Refuse opaque and unregistered children without a declaration. Accept explicit `ReadOnly` and a known zero-tool child. Reject lowering a known floor. |
| `context.publication-reconciled-once-per-run` | Exercise native and foreign calls, changed checksum, same-ID conflict, partial sink failure, retry and recovery. Assert provider blocking and sink counts. |

The modified `subflows` requirement inherits `subflows.effect-derived` and `subflows.effect-tighten-only` from ADR-0091. Preserve their existing `./core` bindings. Correct the latter witness to use `WithChildEffect` at the constructor. Do not register either ID again. Preserve `runtime.suspend-order` and the existing `context.compaction-publication-reconciled`, `context.compaction-publication-reconciled-foreign` and `context.compaction-publication-survives-crash` regressions.

## 6. Handoff and closure

- [x] 6.1 Hand `core/preemption.go`, `core/drive_turn.go`, `core/stream_lifetime.go`, `core/foreign_conversation.go`, `core/native_conversation.go` and `core/recover.go` to `simplify-core-structure`. Preserve continuation, fresh and resumed foreign accounting, constructor refusal and abandonment behavior through their original tests.
- [x] 6.2 Run the bounded targeted lanes in the design. Confirm each new ID has exactly one binding. Preserve inherited bindings.
- [x] 6.3 Run task lint, task spec and task test. Keep this row open until all gates pass.
