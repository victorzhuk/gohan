# Design

## Suspension and resume

Set `BackendVersion: resumeBackendVersion(rt)` in `(*Lifecycle).suspend`. Resolve optional flow-kind and version reporters by explicitly unwrapping both private layers: `*preemptableRT` and `foreignAccountingRuntime`. Embedding `runtime.Runtime` does not promote methods outside that interface. Keep the reporters off the frozen `Runtime` port.

This packet owns the normative Native resume-strategy paragraph in the main `runtime` Contract. Preserve native resume when both versions are empty. A legacy empty version differs from a versioned foreign runtime.

In `(*conversation).Resume`, decode the envelope and validate its checkpoint, run, session and flow bindings before selecting the effective runtime. For a pinned foreign definition, resolve `env.Run.DefinitionVersion` with the same `definitionRuntime` lookup used by `foreignAgentRun`. Refuse a missing pinned definition before token consumption. Validate the backend name against the effective runtime. Use that runtime, not the conversation prototype, for flow kind, backend version and backend validation. The subsequent run must use the same pinned definition.

Add an optional, side-effect-free `DecodeBackend([]byte) error` interface in core without changing `runtime.Runtime`. Eino and ADK use the same decoder for validation and restore. Empty bytes decode successfully. Malformed bytes or an incorrect inner version fail validation. Their graph runtimes accept empty bytes and reject non-empty bytes. Preserve native empty/empty compatibility without consulting a backend decoder.

After envelope validation and effective-runtime lookup, compare versions. For a matching nonempty version, check the backend before `ConsumeIf` when the runtime provides a decoder. A version mismatch or invalid backend selects agent replay or graph refusal. Agent replay clears backend bytes and increments `gohan.resume.fallback_replay` once. A corrupt envelope is refused separately. An external runtime without the optional decoder receives version comparison only.

For each graph refusal, exercise `(*conversation).Resume` with a pending token. Assert `Peek` still succeeds, the run remains `Suspended` with the same suspension token, and the initially empty event log remains empty. Assert the replay counter remains zero. For a version or backend mismatch, resume the same token with a matching runtime and decoder that accepts the stored bytes. Assert one consumption and `ErrTokenConsumed` on the next `Peek`. A corrupt envelope requires a corrected checkpoint before retry.

An encode failure in `batchEffect` is a terminal continuation failure, not an actionable suspension. Wrap only the encoding error. Record the suspension reason as diagnostic text without the token, payload or an unwrap link to the suspension. Preserve `errors.Is` for the encode cause. In particular, `encodeNativeBackend` wraps `types.ErrCheckpointIncompatible`, which maps to `CodeCheckpointIncompat` and HTTP 409. Do not change that mapping.

The returned error must not match `*types.SuspendError` via `errors.AsType`. `core/drive_lifecycle.go`, `core/flow_tool.go`, `core/resume.go` and `core/recover.go` dispatch on that type. The failed run releases its lease and emits no new token, checkpoint or suspension event. A parent receives an ordinary failed sub-flow result and creates no parent token. A child token created before the failure remains pending until expiry. Guard `report.Suspend != nil` before reading taints. Set final taints before encoding once. Use a per-instance or batch-level encoder injection for the failure witness, never a package-global hook.

## Foreign runs and native constructors

Capture the ledger returned by `foreignRun` in the fresh branch. Rebuild `lc` from `c.lifecycleOptions(...)`, `WithLifecycleLedger(ledger)` if non-nil and the existing history-version option, as on resume. Both native constructors check `stack.foreign[name]` after their nil-stack check. Refuse with `fmt.Errorf("gohan: flow %q is registered foreign, not native", name)`.

## Recovery and sub-flow failures

Extract `finishRun(ctx context.Context, runs stores.Runs, lease stores.Lease, state stores.RunState, uncertain []types.CallKey, resultRef string, stop types.StopReason, endpoint string) error` from `finishStore`. Both use identical optional-store narrowing. `abandonRun` calls it with `stores.Failed`, `run.Uncertain`, empty result and endpoint, and `types.StopFailed`.

Pass the child's session ID to `startLeaseHeartbeat`. On each failed renewal call `recordDroppedWrite` with `lease.RunID`, that session ID, and the error. Record exactly one dropped write per failed attempt. Keep updating both lease values after successful renewals. Wrap a failed `persistAskResult` append with `append ask result` and preserve its cause.

## Opaque children

`derivedChildEffect` returns the effect and whether it is known. A registered native child with no tools has a known `ReadOnly` floor. An opaque or unregistered child requires `WithChildEffect`. Explicit effects cannot lower a known floor. This packet owns rule 3 in the main `subflows` Contract and replaces its implicit opaque-child default. Use `WithChildEffect`, the sub-flow option, rather than `WithEffect`.

## Publication reconciliation

Reconcile before every provider call. Validate every loaded publication, including an identity seen earlier. Memoize successful sink publication with its validated payload per run. A changed checksum or same-ID conflicting payload blocks the provider. Retry partial sink failures idempotently. Start a fresh memo on recovery or a new run.

## Verification

Run bounded targeted tests for `./core/...` and the affected adapter and `std/flow` callers. Preserve the existing compaction crash-survival tests. The task table identifies each new scenario's single registry owner and witness. Preserve inherited scenario bindings.

## Handoff to simplify-core-structure

Packet 32 follows this packet in `core/preemption.go`, `core/drive_turn.go`, `core/stream_lifetime.go`, `core/foreign_conversation.go`, `core/native_conversation.go` and `core/recover.go`. After refactoring, rerun the original behavior tests for continuation failure, fresh foreign accounting, native constructor refusal and abandonment stop reason. Preserve resumed foreign accounting and every recovery abandonment route.
