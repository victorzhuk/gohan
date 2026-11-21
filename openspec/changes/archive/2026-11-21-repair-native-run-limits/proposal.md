# Proposal

## Why

`core/build.go:210-217` resolves only named `WithLimits` entries. `core/native_resolve.go:209` ignores a missing entry. A native flow can therefore execute with zero counters even though `limits` requires bounded runs.

`std/presets.go:130-135` installs limit middleware but not the preset limits. `WithLimits` requires a flow name, so the proposed one-argument call cannot compile. The middleware captures preset values independently of the driver's resolved values. An explicit flow override can therefore govern one path while cost and wall-clock checks use another.

The scheduler uses `cfg.plan.MaxParallelTools`, not `cfg.limits.MaxParallelTools` (`core/native_effects.go:53-57`). `std/flow/fork.go:26-34` fixes the fan-out default at 8. Neither path establishes the declared run-level caps.

## What Changes

- Resolve one effective limit set per registered flow. A named `WithLimits` entry overrides the installed preset regardless of option order. A later named entry for the same flow replaces an earlier named entry.
- Required zero fields inherit the corresponding preset field when a preset is installed. Apply documented defaults to remaining zero fields where specified. Without a preset, reject an all-zero set before defaulting. Zero `MaxCost`, `MaxSandboxSeconds`, and `ConsumerStall` remains unbounded, including in a named override.
- Keep preset construction and `Preset.Options()` source-compatible. `WithoutLimits()` continues to omit the preset's limit middleware and tool-chain limit step. It does not make an unbounded native flow valid.
- Carry the effective limits to the driver, middleware, wall-clock enforcement, subflow budgets, tool scheduler, fan-out, and `Explain`. Retain ADR-0151's driver stop versus middleware cost and wall-clock split.
- Enforce `MaxParallelChildren` across the run tree and respect a smaller explicit wave cap. Keep 8 only for a bare recipe with no run limit context.
- Preserve all existing limit and subflow scenarios. Add observable scenarios for precedence, propagation, zero semantics, and concurrency.

## Capabilities

### Modified Capabilities

- `limits`: effective limit resolution and use by every run limit consumer.
- `subflows`: run-tree fan-out cap and default propagation.

## Impact

Core build and run wiring, `std` preset and limit middleware wiring, and fan-out recipes change. Existing code that constructs a limits-less registered flow must install a preset or explicit bounds. Update affected examples, ADR and architecture text, scenario registry, and changelog during implementation. No direct edits to main specs are part of this planning packet.
