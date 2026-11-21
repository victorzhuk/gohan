# Design

## Limit ownership and precedence

`Build` resolves one immutable `RunLimits` value for each registered native or foreign flow. An installed preset supplies the baseline. A named `WithLimits(flow, limits)` supplies the flow override. The named override wins regardless of its position relative to preset options. The last named override for the same flow wins. Preserve the existing two-argument `WithLimits` API and the existing preset `Options()` call shape.

For `MaxTurns`, `MaxToolCalls`, `MaxWallClock`, `SoftRatio`, `MaxDepth`, `MaxParallelChildren`, `MaxParallelTools`, and `MaxBlobBytes`, zero in a named override inherits the installed preset's value. When no preset supplies a value, use the documented defaults for `MaxTurns` 20, `MaxToolCalls` 50, `MaxWallClock` 10 minutes, `SoftRatio` 0.8, and `MaxBlobBytes` 256 MiB. The other required fields must be positive. Reject negative values and invalid `SoftRatio` rather than treating them as zero. An absent or all-zero explicit set without a preset fails before defaulting. An explicit zero `MaxCost`, `MaxSandboxSeconds`, or `ConsumerStall` is unbounded and does not inherit. With no named override, retain the preset's values.

`WithoutLimits()` retains its current chain and middleware opt-out. Its options do not install a preset limit baseline. An independently supplied named limit remains valid. It does not disable the driver's safety bounds. Update its documentation and existing tests rather than removing them.

## Enforcement

The resolved value is the authority for native and foreign execution, `Explain`, subflow derivation, and run-scoped limit middleware. Do not let middleware captured from `Preset.Limits` silently override a named flow value. Preserve the public standalone middleware behavior when no resolved run limit exists. Keep the ledger per run and the tree budget shared as ADR-0151 requires. Driver effect boundaries own `StopLimit`; middleware owns cost and wall-clock aborts. Preserve batch reservation and refund semantics from `limits`.

Clamp the scheduler's effective tool parallelism to `RunLimits.MaxParallelTools` and any tighter existing strategy or stack cap. Supply the effective child cap through the run context to `Fork` and `MapReduce`. A tree-scoped admission mechanism must limit simultaneous children across overlapping waves. An explicit wave cap may further restrict, not bypass, the tree cap. A recipe invoked without run limits retains the existing default of 8 and its shared wave behavior. Do not assume `LimitsState` currently carries limit values.

Update the architecture's `NativeSpec` description to match ADR-0151. Record the preset baseline, precedence, zero rules, and compatibility impact in an ADR. Keep existing preset constructors, copyable chain data, explicit overrides, and limit accounting tests.

## Verification

Use observable provider and tool calls, terminal events, cancellation, concurrency barriers, ledger values, and `Explain` output. Exercise preset-only, explicit-only, both option orders, duplicate named options, partial and invalid fields, and `WithoutLimits`. Prove override values reach both driver and middleware with a cost or wall-clock violation that differs from the preset. Check `MaxParallelTools`, overlapping fan-out waves, and explicit wave caps. Preserve existing scenario bindings and add the delta scenarios to the registry with exact passing subtests.

Run targeted core, `std/limit`, `std/flow`, foreign backend and examples lanes. Close with `task lint`, `task spec`, and `task test`. `task spec` includes `spec:types` and the full-tag spec gate.
