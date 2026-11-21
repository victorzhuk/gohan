# ADR-0207: Native run limits resolve strictly per flow

Date: 2026-11-21
Status: Accepted (repair-native-run-limits)

## Context

`Build` resolved only named `WithLimits` entries, and `resolveNative` ignored a missing entry: a registered native or foreign flow could execute with zero counters even though the `limits` capability requires bounded runs. `Preset.Options()` installed the preset's limit middleware but never the preset's limits, so an explicit flow override could govern the driver while cost and wall-clock checks inside the middleware used the captured preset values. The tool scheduler used only the strategy's `MaxParallelTools`, and `Fork`/`MapReduce` fixed their fan-out default at 8 regardless of the run's `MaxParallelChildren`.

## Decision

- **One effective set per flow.** `Build` resolves one immutable `RunLimits` for every registered native and foreign flow: the last named `WithLimits(flow, …)` when present, else the installed baseline. `WithLimitBaseline` stores one baseline value separately from the named map, so resolution is independent of option order. A registered flow with neither a named entry nor a baseline fails `Build` naming the flow (STRICT), before any provider call.
- **Baseline option.** `gohan.WithLimitBaseline(types.RunLimits)` carries the baseline; `Preset.Options()` appends it alongside the preset's limit middleware, keyed on the same condition (the preset's `KindLimit` chain step). `WithoutLimits()` therefore installs no baseline; an independently supplied named limit stays valid. The two-argument `WithLimits` and the preset field shapes are unchanged.
- **Zero rules.** In a named override, zero `MaxTurns`, `MaxToolCalls`, `MaxWallClock`, `SoftRatio`, `MaxDepth`, `MaxParallelChildren`, `MaxParallelTools`, `MaxBlobBytes` inherit the baseline, then the documented defaults (20 / 50 / 10m / 0.8 / 256 MiB); depth and the two parallel caps must be positive. Zero `MaxCost`, `MaxSandboxSeconds`, `ConsumerStall` stays unbounded and never inherits; without a named override the baseline values stand. Negatives and `SoftRatio` outside [0, 1] always fail naming the flow. `Build` warns once per flow through the configured `slog` logger when the resolved `MaxCost` is 0 and the baseline is not `types.BatchLimits`; no metric is invented.
- **Context-resolved middleware.** `std/limit.Limits` and `std/limit.ToolLimits` prefer `chains.RunLimitsFrom(ctx)` over their captured argument; standalone use without a run context keeps the configured behavior. ADR-0151's split stands: the driver owns `StopLimit` at effect boundaries, middleware owns cost and wall-clock aborts, and the ledger stays per run with the tree budget shared.
- **Run-tree propagation.** `chains.WithRunLimits` installs the resolved limits beside every `WithLimitsState` run creation — `newRun`, `newResumeRun`, `foreignAgentRun` and the recovery re-drive — so the whole run and every sub-flow context carry the same values. `WithRunLimits` also installs the tree admission gate sized by `MaxParallelChildren` once per tree; sub-flows inherit it.
- **Scheduler clamp.** The batch scheduler runs at the tighter of the strategy/stack cap and the resolved `MaxParallelTools`; a plan that left the cap unset keeps the sequential floor of 1.
- **Tree admission in fan-out.** `Fork` and `MapReduce` cap each wave at `min(explicit cap or limits.MaxParallelChildren, gate capacity)`, and every child holds the shared tree gate across overlapping waves, releasing it on completion or cancellation. An explicit `WithParallelism(n)` only tightens. A bare recipe with no run-limit context and no explicit cap keeps the shared construction semaphore of 8, which is also what an explicit cap without a gate keeps.

## Consequences

- Unbounded native flows are a build failure, not a runtime accident. Existing callers that registered flows without limits must install a preset, a baseline, or named bounds.
- Override and middleware can no longer disagree: the middleware charges and aborts against the value the driver and `Explain` report.
- Fan-out concurrency is observable against the declared tree cap instead of a constant, without changing recipes that run outside a run tree.
- No port or stored shape changes; the option surface grows additively (`WithLimitBaseline`) and every existing signature keeps its shape.

## References

- `core/limits.go` - baseline option and `resolveLimits` precedence, inheritance and rejection rules.
- `core/build.go` - per-flow resolution over the registered set and the unbounded-cost warning.
- `core/native_resolve.go` - required limits lookup for every resolved definition.
- `core/native_effects.go` - scheduler clamp.
- `core/native_conversation.go`, `core/foreign_conversation.go`, `core/recover.go` - `WithRunLimits` install sites.
- `std/limit/run.go`, `std/presets.go` - context-resolved middleware and the preset baseline.
- `std/flow/fork.go` - wave cap and tree gate admission.
- `docs/adr/0151-native-registration-and-accounting-split.md` - the registration and accounting split this change preserves.
- `docs/adr/0147-limit-termination-semantics.md` - driver stop versus middleware abort.
