# ADR-0214: Run integrity across suspension and recovery

Date: 2026-11-26
Status: Accepted (repair-run-integrity)

## Context

Foreign checkpoints omit backend versions, forcing replay or refusal even on the same version. Fresh foreign runs omit ledger totals. Native constructors accept foreign registrations. The suspension path swallows encode errors, abandonment skips stop-reason recording, and child heartbeat and ask-persistence failures lack context. Compaction publications repeat before every provider call. An opaque child can silently inherit `ReadOnly`.

## Decision

- **Backend version at suspension.** `(*Lifecycle).suspend` records the backend runtime's `BackendVersion`. The driver peels `*preemptableRT` and `foreignAccountingRuntime` first because the frozen `Runtime` port promotes neither reporter.
- **Resume validates before consumption.** `Resume` decodes the envelope, resolves the pinned effective runtime through the `definitionRuntime` lookup, refuses a missing pinned version, validates the backend name, compares versions, then hands matching nonempty-version bytes to the optional `DecodeBackend`. Empty/empty versions consult no decoder. A runtime without a decoder keeps version comparison. A mismatch or rejected bytes replays agents and refuses graphs. A corrupt envelope is refused separately.
- **Optional decoder.** `DecodeBackend([]byte) error` is side-effect-free and outside the port. Eino and ADK accept empty bytes and their own versioned envelope. Graph runtimes accept empty bytes only.
- **Terminal continuation failure.** A suspended-batch encode failure wraps only the encode cause and carries the suspension reason as text. It never unwraps to `*types.SuspendError`.
- **Fresh foreign ledger and constructor refusal.** The fresh foreign run binds the ledger `foreignRun` returns. Both native constructors refuse a foreign name with `gohan: flow %q is registered foreign, not native`.
- **Terminal narrowing for abandonment.** One package-level `finishRun` performs the optional-store narrowing. `abandonRun` writes `Failed` with `StopFailed`.
- **Sub-flow visibility and admission.** Each failed child lease heartbeat records one dropped write with `lease.RunID` and the child session ID. `persistAskResult` wraps append failures. `FlowAsTool` refuses an opaque or unregistered child until `WithChildEffect` declares an effect and never lowers a known floor.
- **Publication memo.** Reconciliation validates every loaded publication, publishes to sinks once per run per identical validated payload, blocks a changed checksum or same-ID conflict, retries partial sink failures and starts fresh on recovery or a new run.

## Consequences

- Native and foreign run paths and their test fixtures change.
- Empty versions remain equal. A legacy empty checkpoint resumed by a versioned foreign runtime takes the agent replay or graph refusal path.
- Previously accepted foreign names and undeclared opaque children are refused.
- The `simplify-core-structure` handoff preserves the behavior witnesses after refactoring.

## References

- `core/lifecycle_terminal.go`, `core/recover.go` - terminal writes and abandonment.
- `core/resume.go`, `core/checkpoint_envelope.go`, `core/lifecycle_suspend.go`, `core/definition_options.go` - checkpoint validation and runtime selection.
- `core/preemption.go`, `core/foreign_accounting.go`, `core/foreign_conversation.go`, `core/stream_lifetime.go`, `core/native_conversation.go` - runtime wrappers, foreign accounting and constructors.
- `adapter/eino/runtime.go`, `adapter/adkgo/runtime.go`, `adapter/eino/einoflow/graph.go`, `adapter/adkgo/adkflow/graph.go` - backend decoders.
- `core/drive_turn.go`, `core/native_effects.go`, `core/compaction_stage.go`, `core/build.go` - continuation encoding and publication reconciliation.
- `core/flow_tool.go` - child lease heartbeats and effect admission.
- `openspec/specs/runtime/spec.md`, `openspec/specs/recovery/spec.md`, `openspec/specs/subflows/spec.md`, `openspec/specs/flow/spec.md`, `openspec/specs/context/spec.md` - synced requirements.
