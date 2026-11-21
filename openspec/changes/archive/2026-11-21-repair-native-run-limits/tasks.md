# Tasks

## 1. Resolve limits

- [x] 1.1 Implement the preset baseline and named override precedence in `Build`. Preserve the two-argument `WithLimits` API and preset `Options()` compatibility. Reject missing or all-zero limits without a preset before defaults.
- [x] 1.2 Implement field inheritance, documented defaults, optional zero-as-unbounded semantics, and invalid-value rejection. Resolve native and foreign definitions consistently.
- [x] 1.2a Preserve the required `Build` warning when `MaxCost` is unset outside `Batch`. Test warning emission without inventing an unregistered metric.
- [x] 1.3 Test preset-only, explicit-only, option order, duplicate named entries, partial overrides, invalid values, optional zeros, and `WithoutLimits`. Assert failed builds make no provider call.

## 2. Propagate and enforce

- [x] 2.1 Make the resolved per-flow limits govern the driver, run-scoped model and tool limit middleware, wall clock, subflow budget, and `Explain`. Preserve standalone middleware use without a run-scoped value and the ADR-0151 accounting split.
- [x] 2.2 Clamp tool scheduling by the resolved `MaxParallelTools` and existing tighter caps. Test actual concurrent tools, not only resolved configuration.
- [x] 2.3 Propagate `MaxParallelChildren` to `Fork` and `MapReduce`. Enforce one run-tree cap across overlapping waves and a tighter explicit wave cap. Preserve the bare-recipe fallback of 8.
- [x] 2.4 Preserve batch reservation, refund, terminal and foreign-backend semantics. Add observable tests that distinguish preset and override cost and wall-clock limits.

## 3. Contracts and closure

- [x] 3.1 Register and bind every new delta scenario to an exact test subtest. Preserve existing limit, subflow, and preset scenarios.
- [x] 3.2 Update the applicable ADR, architecture, API documentation, examples, and changelog. Describe the preset and `WithoutLimits` compatibility rules.
- [x] 3.3 Run targeted core, `std/limit`, `std/flow`, foreign backend, and examples tests. Include overlapping-wave and cancellation witnesses.
- [ ] 3.4 Run `task lint`, `task spec`, and `task test`. Resolve failures before closure.

  Evidence: all nine delta scenarios pass in `TestLimitResolutionScenarios` and `TestSubflowFanCap`; targeted core, `std/limit`, `std/flow`, foreign backend and examples lanes pass. `task spec` and `task test` are green on every non-container leg; the container prerequisites (Docker daemon, PostgreSQL, Redis) are unavailable here, so their legs report incomplete evidence instead of passes. `golangci-lint` is absent, so `task lint` was not run. Recorded as incomplete, not waived.