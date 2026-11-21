## ADDED Requirements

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
