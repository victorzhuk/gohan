# Run limits and uncertainty

Capability: `limits` · Spec v1.5 (ADR-0119) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `limits` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.13b Run limits and outcome uncertainty

```go
type RunLimits struct {
	MaxTurns     int
	MaxToolCalls int
	MaxCost      float64
	MaxWallClock time.Duration
	SoftRatio    float64
	MaxDepth            int
	MaxParallelChildren int
	MaxParallelTools    int
	ConsumerStall       time.Duration
	MaxSandboxSeconds   float64
	MaxBlobBytes        int64
}

var (
	InteractiveLimits = RunLimits{ConsumerStall: 30 * time.Second, MaxTurns: 6, MaxToolCalls: 20, MaxWallClock: 60 * time.Second, SoftRatio: 0.8, MaxDepth: 2, MaxParallelChildren: 8, MaxParallelTools: 8}
	AgenticLimits     = RunLimits{ConsumerStall: 120 * time.Second, MaxTurns: 50, MaxToolCalls: 200, MaxWallClock: 30 * time.Minute, SoftRatio: 0.8, MaxDepth: 2, MaxParallelChildren: 8, MaxParallelTools: 8}
	BatchLimits       = RunLimits{MaxTurns: 20, MaxToolCalls: 100, MaxWallClock: 10 * time.Minute, SoftRatio: 0.9, MaxDepth: 1, MaxParallelChildren: 4, MaxParallelTools: 4}
)

type LimitExceededError struct {
	Limit string
	Value float64
}

type UncertainOutcomeError struct {
	Out       any
	Uncertain []CallKey
}
```

Defaults for fields a preset leaves zero: `MaxTurns 20`, `MaxToolCalls 50`, `MaxWallClock 10m`, `SoftRatio 0.8`, `MaxBlobBytes 256 MiB` (`messages`); `MaxSandboxSeconds` 0 is unbounded, as `ConsumerStall` 0 and `MaxCost` 0 are; every preset sets its own `MaxTurns`/`MaxToolCalls` (`Interactive` 6/20, `Agentic` 50/200, `Batch` 20/100). Reaching `MaxTurns` or `MaxToolCalls` ends the run with `Done{Reason: StopLimit}` — not resumable, with the partial outcome reported normally. Exceeding `MaxCost` or `MaxWallClock` aborts the run with `*LimitExceededError`, not resumable (ADR-0147); a steer-drain turn counts against `MaxTurns` and runs only while turns remain (`flow`, `runtime`); crossing `SoftRatio` emits `LimitWarning` once. Limits are enforced in the chains, so they apply under any backend.

Defaults: `std.Interactive()`, `std.Agentic()` and `std.Batch()` install the matching `*Limits` value; a flow with zero `RunLimits` and no preset fails `Build` (unbounded runs are never implicit). `MaxCost` defaults to 0 = unlimited and `Build` warns when it is unset outside `Batch`. Cost is computed by the model chain's telemetry step at message end from `Usage × Pricing` (cached input at `CachedInput`, cache writes per `SocializeCacheWrites`) plus `Usage.SandboxSeconds × Pricing.SandboxSecond`, accumulated on the run and the tree, and checked against `MaxCost` after every model call and tool call.

A flow whose run finished with journal entries in `Outcome: Unknown` returns `*UncertainOutcomeError{Out, Uncertain}` instead of a clean result; `Done.Uncertain` carries the same list for `Conversation`. Before that, the harness runs each tool's `Verify` (`tools`) to reconcile what it can; business code decides the rest (alert, compensate). gohan never reports a run as clean over an unknown write.


## Requirements

### Requirement: Defaults and cost

The harness MUST reject a flow built with zero `RunLimits` and no preset, and MUST accumulate cost across the run tree against `MaxCost`.

#### Scenario: unbounded run rejected
ID: `limits.unbounded-rejected`
- WHEN a flow is built with zero `RunLimits` and no preset
- THEN `Build` fails naming the flow

#### Scenario: cost accumulates across tree
ID: `limits.cost-accumulates`
- WHEN a parent and two children each spend 0.04 with `MaxCost: 0.10` on the tree
- THEN the third spend triggers `*LimitExceededError{Limit: "MaxCost"}` and `Done.Cost` on the root equals the sum spent

### Requirement: Run limits

The harness MUST stop a run with `Done{Reason: StopLimit}` when `MaxTurns` or `MaxToolCalls` is reached at an effect boundary, and MUST abort with `*LimitExceededError` when `MaxCost` or `MaxWallClock` is exceeded. A ledger reservation exceeding the remaining `MaxToolCalls` MUST refuse the whole batch before any call executes, without charging it, and the native driver MUST return the error matching `types.ErrBatchOverrun` directly. If `runtime.Batch.Run` instead returns an error matching `types.ErrBatchOverrun`, the native driver MUST refund the reservation and return `*LimitExceededError{Limit: "MaxToolCalls"}`. The foreign path renders reservation failures per call as permanent `not_executed:` results. Wall clock MUST be measured on monotonic time.

#### Scenario: hard cost abort
ID: `limits.hard-cost-abort`
- WHEN cumulative cost exceeds `MaxCost`
- THEN the run aborts with `*LimitExceededError{Limit: "MaxCost"}` before the next model call; `LimitWarning` was emitted once at `SoftRatio`

#### Scenario: wall clock
ID: `limits.wall-clock`
- WHEN a run exceeds `MaxWallClock` during a tool call
- THEN the tool's ctx is cancelled and the run aborts

#### Scenario: provider calls count
ID: `limits.provider-calls-count`
- WHEN `MaxToolCalls` is 3 and one model response performs three provider searches
- THEN the next ledger reservation is refused with an error matching `types.ErrBatchOverrun` and spends no additional budget

#### Scenario: wall clock is monotonic
ID: `limits.wall-clock-monotonic`
- WHEN the run's budget is measured while the system wall clock is stepped backwards by one hour
- THEN `MaxWallClock` still expires after the configured duration of elapsed monotonic time

#### Scenario: limits under foreign backend
ID: `limits.limits-under-foreign-backend`
- WHEN the same limits are configured on an eino graph flow
- THEN the same scenarios pass

### Requirement: Effective per-flow limit resolution

`Build` SHALL resolve limits per flow from the preset, then the last named `WithLimits`, regardless of option order. Without a preset it SHALL reject missing or all-zero limits before defaulting. Required zeros inherit the preset, then documented defaults. Depth, parallel children and parallel tools must be positive. Reject negatives and invalid `SoftRatio`. In a named override, zero `MaxCost`, `MaxSandboxSeconds` or `ConsumerStall` means unbounded.

#### Scenario: named override wins in both option orders
ID: `limits.override-option-order`
- **WHEN** a flow uses a preset and a named override with different `MaxTurns` values, in either option order
- **THEN** `Explain` and the running driver use the named value

#### Scenario: zero field inherits and optional zero remains unbounded
ID: `limits.override-zero-semantics`
- **WHEN** a named override sets `MaxTurns` to zero and `MaxCost` to zero over a preset with both values positive
- **THEN** the effective turn limit is the preset value and the cost limit is unbounded

#### Scenario: no implicit all-zero limits
ID: `limits.native-no-implicit-bounds`
- **WHEN** a registered flow has neither a preset nor a nonzero named limit set
- **THEN** `Build` fails naming the flow before any provider call

#### Scenario: preset opt-out retains explicit limits
ID: `limits.preset-optout-explicit-bounds`
- **WHEN** `WithoutLimits()` is composed with a valid named `WithLimits` option
- **THEN** the preset limit middleware and tool-chain step are absent and the named driver bounds remain effective

### Requirement: Resolved limits govern run consumers

The driver, run-scoped limit middleware, wall-clock enforcement, subflow budgets, and `Explain` SHALL use the same effective per-flow limits. Standalone limit middleware SHALL retain its configured behavior without a run-scoped value. The scheduler SHALL enforce `MaxParallelTools` and any tighter strategy or stack cap. Driver stop, middleware abort, and batch reservation behavior SHALL retain the existing run-limits contract.

#### Scenario: override governs cost and turn limits
ID: `limits.override-enforced`
- **WHEN** a preset and named override have different cost and turn limits
- **THEN** the run stops or aborts at the named values and `Explain` reports those same values

#### Scenario: tool scheduler respects resolved cap
ID: `limits.parallel-tools-resolved`
- **WHEN** a run schedules parallel tools with `MaxParallelTools` set to two
- **THEN** at most two tools execute concurrently even when the strategy allows more
