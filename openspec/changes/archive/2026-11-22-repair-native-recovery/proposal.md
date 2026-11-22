# Proposal

## Why

Recovery fails or misroutes on the documented construction path, verified at `54abbdb5`:

- `Stack.Recover` resolves a run's backend only from the separate recovery registry: `core/recover.go:120,161` and `core/recover_preempted.go:74` look up `s.recovery[run.Flow]` and call `abandonRun` (finish `Failed` with `Uncertain`) when the entry is absent. `WithNativeAgent` never populates that registry (`core/native_options.go:56-61`); only `WithRecoveryRuntime` does (`core/build_options.go:218-225`). A service that registers a native definition, configures recovery stores and crashes loses an otherwise recoverable run: it is closed as `Failed{Uncertain}` instead of replayed. Both shipped examples compensate by hand (`examples/temporal-travel/main.go:127`, `examples/ops-agent/fixtures.go:413`), which is the symptom, not the contract.
- Recovery applies a chained checkpoint's decision at the wrong level. The live resume path gates on `chainResume := cp.Child != ""` and forwards the decision to the child through `subflowResumer.ResumeChild` (`core/resume.go:470-475,581`); `replayState` runs `applyResume` unconditionally on the parent state with the consumed input (`core/recover.go:667`). After a crash in the consume-to-lease window: a delivery settles the parent's pending subflow call with the raw data as its tool result (`appendResumeResults`, `core/resume.go:912-928`), and an edit rewrites the arguments of **every** pending call (`core/resume.go:890-893`), while the live edit contract touches only the head call and keeps the queue tail's arguments (`applyEdit`, `core/resume.go:757-789`).
- One failing run stops the sweep: `Recover` returns on the first `recoverRun` error (`core/recover.go:53-57`), so later stale runs wait a full reaper cadence (60 s), and a run that finished with uncertain calls aborts the loop through `UncertainOutcomeError`. Reclaim and resume-lease acquisition errors are swallowed with `return nil` and no log or counter (`core/recover.go:161` region), so a store outage is invisible until the next sweep.
- `Cancel` reads `Mode` from a synthesized local run (`core/conversation.go:668-675`). The local shadow run therefore cannot use that guard. Cross-instance lookup instead returns a stored run, so its mode must not be discarded.

## What Changes

- Resolve an explicitly registered recovery runtime first, then derive the native runtime from a resolved native definition. Foreign flows still require explicit registration. Apply the choice consistently to checkpoint decoding and the recovered drive.
- Route consumed chained decisions to the child as live resume does. Preserve child re-suspension, parent settlement, approval state, and token fencing across repeated recovery.
- Isolate per-run failures in all recovery passes. Return joined failures after independent work completes, while honoring cancellation and preserving discovery failures.
- Correct shadow cancellation without polling the primary session lease. Preserve authorization, signaling, and primary cancellation behavior.
- Document the selected backend order and recovery parity in an ADR and architecture documentation. Register and bind the recovery scenarios in this change.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `recovery`: backend selection, chained decision parity, sweep failures, and safe repeated recovery.
- `runtime`: shadow cancellation behavior.

## Impact

Recovery, resume, cancellation, recovery examples, tests, scenario registry, architecture documentation and changelog change. The explicit runtime override must work during both decoding and driving, not only selection.

The `repair-native-run-limits` change can make native builds without limits fail. Recovery fixtures and examples must configure valid limits or compose a suitable preset. No limits-less build is assumed to remain valid.
