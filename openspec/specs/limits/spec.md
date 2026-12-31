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
	MaxTotalTokens      int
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

Defaults for fields a preset leaves zero: `MaxTurns 20`, `MaxToolCalls 50`, `MaxWallClock 10m`, `SoftRatio 0.8`, `MaxBlobBytes 256 MiB` (`messages`). Zero `MaxSandboxSeconds`, `ConsumerStall`, `MaxCost` or `MaxTotalTokens` is unbounded. Every preset sets its own `MaxTurns`/`MaxToolCalls` (`Interactive` 6/20, `Agentic` 50/200, `Batch` 20/100). Reaching `MaxTurns` or `MaxToolCalls` ends the run with `Done{Reason: StopLimit}`, not resumable, with the partial outcome reported normally. Exceeding `MaxCost`, `MaxTotalTokens` or `MaxWallClock` aborts the run with `*LimitExceededError`, not resumable (ADR-0147, ADR-0243). A steer-drain turn counts against `MaxTurns` and runs only while turns remain (`flow`, `runtime`).

`std.Interactive()`, `std.Agentic()` and `std.Batch()` install the matching `*Limits` value. A flow with zero `RunLimits` and no preset or baseline fails `Build`. `MaxCost` defaults to unlimited and `Build` warns when it is unset outside `Batch`. The model limit step charges settled `Usage × Pricing`, including sandbox seconds, as cost. It counts input, cached input, cache write and output tokens in the same charge. `Usage.InputTokens` excludes cached input and cache writes. An adapter subtracts both reported cache categories from the provider prompt total when they are included in it. A cache mark fills only an unreported category.

The token cap compares the run tree's total. At `SoftRatio` or higher, a limit step emits `LimitWarning` once per run and limit name. Equality with the cap is allowed. A total above the cap aborts. Stores that implement `RunSpendRecorder` save spent tokens beside cost at suspension, and resume and recovery seed the ledger from those values. `MemoryRuns` implements the optional recorder. A record without `Tokens` seeds zero. `WithoutLimits()` leaves the named bounds resolved but removes cost and token settlement and prechecks until the caller composes the limit steps.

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

The harness MUST stop a run with `Done{Reason: StopLimit}` when `MaxTurns` or `MaxToolCalls` is reached at an effect boundary, and MUST abort with `*LimitExceededError` when `MaxCost` or `MaxWallClock` is exceeded. Wall clock MUST be measured on monotonic time.

#### Scenario: hard cost abort
ID: `limits.hard-cost-abort`
- WHEN cumulative cost exceeds `MaxCost`
- THEN the run aborts with `*LimitExceededError{Limit: "MaxCost"}` before the next model call; `LimitWarning` was emitted once at `SoftRatio`

#### Scenario: wall clock
ID: `limits.wall-clock`
- WHEN a run exceeds `MaxWallClock` during a tool call
- THEN the tool's ctx is cancelled and the run aborts

#### Scenario: wall clock is monotonic
ID: `limits.wall-clock-monotonic`
- WHEN the run's budget is measured while the system wall clock is stepped backwards by one hour
- THEN `MaxWallClock` still expires after the configured duration of elapsed monotonic time

### Requirement: Batch reservation refusal

A ledger reservation exceeding the remaining `MaxToolCalls` MUST refuse the whole batch before any call executes, without charging it, and the native driver MUST return the error matching `types.ErrBatchOverrun` directly.

```go
var ErrBatchOverrun = errors.New("gohan: tool batch exceeds MaxToolCalls")
```

#### Scenario: provider calls count
ID: `limits.provider-calls-count`
- WHEN `MaxToolCalls` is 3 and one model response performs three provider searches
- THEN the next ledger reservation is refused with an error matching `types.ErrBatchOverrun` and spends no additional budget

### Requirement: Reservation refund and foreign mapping

If `runtime.Batch.Run` instead returns an error matching `types.ErrBatchOverrun`, the native driver MUST refund the reservation and return `*LimitExceededError{Limit: "MaxToolCalls"}`. The foreign path renders reservation failures per call as permanent `not_executed:` results.

#### Scenario: limits under foreign backend
ID: `limits.limits-under-foreign-backend`
- WHEN the same limits are configured on an eino graph flow
- THEN the same scenarios pass

### Requirement: Effective per-flow limit resolution

`Build` SHALL apply the last named `WithLimits` over the baseline regardless of option order. With no baseline, missing or all-zero limits fail before defaulting. Required zeros inherit the baseline, then defaults. Depth and parallelism bounds must be positive. Reject negatives and invalid `SoftRatio`. A named zero `MaxCost`, `MaxTotalTokens`, `MaxSandboxSeconds` or `ConsumerStall` is unbounded, even over a positive baseline.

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

#### Scenario: negative token bound rejected
ID: `limits.token-budget-negative-rejected`
- **WHEN** a named override sets `MaxTotalTokens` to -1, or the installed baseline sets it to -1 with no named entry
- **THEN** `Build` fails naming the flow and the field before any provider call

#### Scenario: unset token bound stays unbounded
ID: `limits.token-budget-unset`
- **WHEN** a flow uses `std.Agentic()` with no token bound and its runs consume 10 000 000 tokens within the other limits
- **THEN** no run aborts on tokens, `Explain` reports `MaxTotalTokens` 0 and `Build` emits no token warning

#### Scenario: named zero never inherits a positive token baseline
ID: `limits.token-budget-baseline-zero`
- **WHEN** the installed baseline sets `MaxTotalTokens` to 1 000 and a named override sets it to zero, in either option order
- **THEN** the overridden flow is unbounded for tokens and `Explain` reports 0
- **AND** a flow without a named entry resolves 1 000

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

### Requirement: Run token budget

Each measured model call MUST add `InputTokens + CachedInputTokens + CacheWriteTokens + OutputTokens` to the run and tree totals, estimates included, from the same settled usage the cost prices. For a positive `MaxTotalTokens`, reaching `SoftRatio` times the bound MUST emit one `LimitWarning` per run and limit name. A tree total above the bound MUST abort with a non-resumable `LimitExceededError` before another model or tool call; equality stays allowed.

#### Scenario: token budget aborts the run
ID: `limits.token-budget-abort`
- **WHEN** `MaxTotalTokens` is 1 000 with `SoftRatio` 0.8, and three model calls each report 300 input and 100 output tokens
- **THEN** `LimitWarning{Limit: "MaxTotalTokens"}` is emitted once after the second call, and the run aborts with `*LimitExceededError{Limit: "MaxTotalTokens", Value: 1200}` after the third call before any further model or tool call

#### Scenario: cache tokens count toward the budget
ID: `limits.token-budget-counts-cache`
- **WHEN** `MaxTotalTokens` is 1 000 and one model call reports 100 input, 600 cached input, 200 cache write and 150 output tokens
- **THEN** the run aborts with `*LimitExceededError{Limit: "MaxTotalTokens", Value: 1050}`

#### Scenario: token budget spans the run tree
ID: `limits.token-budget-tree`
- **WHEN** `MaxTotalTokens` is 1 000 on the tree and a parent and two children each consume 400 tokens
- **THEN** the third spend aborts with `*LimitExceededError{Limit: "MaxTotalTokens", Value: 1200}`, which is the tree total
- **AND** no per-run total is reported as the tree total

#### Scenario: provider and cache-mark overlap counts once
ID: `limits.token-budget-overlap`
- **WHEN** a provider reports cached input inside its prompt total and the request also carries a cache mark for the same prefix
- **THEN** settlement prices the prefix once at the cached rate, the token total equals the disjoint category sum, and the charge agrees with both

#### Scenario: warning scope and threshold equality
ID: `limits.token-budget-warning-scope`
- **WHEN** a run's tree total reaches exactly `SoftRatio` times the token bound and also crosses `SoftRatio` for cost
- **THEN** the run emits one warning for `MaxTotalTokens` and one for `MaxCost`, a later crossing of either limit adds none, and a sibling run's crossing emits its own

#### Scenario: child token warning reaches the parent stream
ID: `limits.token-budget-warning-relay`
- **WHEN** a child run crosses the token threshold
- **THEN** the parent's public stream carries its `LimitWarning` with the limit name and ratio only, and no child content

#### Scenario: exact cap allows the next call
ID: `limits.token-budget-equality`
- **WHEN** the tree token total exactly equals `MaxTotalTokens` before the next model call and tool call
- **THEN** both calls start, and only a later settlement above the bound aborts

#### Scenario: both prechecks refuse an over-budget tree
ID: `limits.token-budget-precheck`
- **WHEN** the tree token total is already above the bound when a model call and a tool call are attempted
- **THEN** both are refused before provider or tool entry with `*LimitExceededError{Limit: "MaxTotalTokens"}`

### Requirement: Token settlement once per call

A model call MUST settle once, at the run's limit step, at message end. The settlement MUST add cost and tokens to the run and the tree in one ledger charge. Every ledger charge MUST count tokens. No other step MAY charge model token usage. A call redirected to a successor profile MUST settle once at the successor profile's pricing.

#### Scenario: recipe repair settles once
ID: `limits.token-budget-recipe-settlement`
- **WHEN** a recipe repairs inside a run capped by `MaxCost` and `MaxTotalTokens`
- **THEN** each attempt is charged once by the limit step, the recipe consumer charges nothing, and the run's cost and token totals equal the settled usage

#### Scenario: failed attempt settles its reported usage
ID: `limits.token-budget-failed-attempt`
- **WHEN** a measured model call fails, ends the step without a retry or redirect, and its settlement crosses the token bound
- **THEN** the attempt's own error is returned and the next model call is refused with `*LimitExceededError{Limit: "MaxTotalTokens"}` carrying the tree total

### Requirement: Redirect settlement pricing

A redirected call MUST record the successor as the served profile before settlement, so the charge prices at the successor's pricing. The redirect helper is shared by native runs and recipes, so native successor pricing moves with it. A failed attempt that retries or redirects inside the same step settles nothing on its own. A discarded hedge attempt MUST be charged once by the hedge step, with tokens counted; its overrun refuses the next call.

#### Scenario: native redirect prices at the successor
ID: `limits.token-budget-redirect-pricing`
- **WHEN** a native call redirects to a successor with a different `Pricing`
- **THEN** exactly one charge occurs, priced at the successor profile, and its tokens count once

#### Scenario: hedge loser counts once
ID: `limits.token-budget-hedge-loser`
- **WHEN** a hedge discards one attempt and serves from the other
- **THEN** the discarded attempt's reported usage is charged once with tokens counted, the serving attempt settles once, and no attempt is charged twice

### Requirement: Token budget across suspension

On stores implementing `RunSpendRecorder`, the token bound MUST stay cumulative across suspension and recovery. The root run record MUST persist the tree total before suspension releases its lease. Resume and recovery MUST restore that total once. A resumed descendant MUST check and charge the same total without replaying prior usage. A resumed run MUST NOT emit a second token warning if it emitted one before suspension.

#### Scenario: recovery seeds spent tokens
ID: `limits.token-budget-recovery-seed`
- **WHEN** a run suspends after spending 900 tokens of a 1 000 bound and resumes on a fresh stack
- **THEN** the resumed ledger starts at 900, and the next 200-token settlement aborts with `*LimitExceededError{Limit: "MaxTotalTokens", Value: 1100}`

### Requirement: Bounds require the limit step

Model settlement and step prechecks MUST require the corresponding limit step. `FlowAsTool` MUST also check the tree token bound at its boundary. `WithoutLimits()` MUST remove the preset steps and disable that boundary check. A named bound stays resolved and visible in `Explain`; callers can compose limit steps explicitly.

#### Scenario: opt-out leaves the token bound unenforced
ID: `limits.token-budget-optout`
- **WHEN** `WithoutLimits()` is composed with a named `WithLimits` that sets `MaxTotalTokens` to 1 000
- **THEN** no model call settles cost or tokens, `Explain` still reports the resolved bound, and no settlement abort occurs

### Requirement: Live run progress persistence

Live runs MUST persist turn, cost, token, and admitted tool-call progress at recoverable effect boundaries when the store implements `RunProgressRecorder`.

The `stores.Run` handle gains the `AdmittedCalls` field. A nil slice means admission progress is unknown, not zero.

#### Scenario: Recovery keeps live-run budgets across ordinary turn crash
ID: `limits.recovery-keeps-live-progress`
- **WHEN** a run started via `Send` records spend and a tool admission at a recoverable boundary, crashes mid-turn, and is recovered
- **THEN** recovery restores turns, cost, tokens and admitted call IDs for this run. Replaying a prepaid call consumes no second slot

### Requirement: MaxToolCalls stops before next model turn

Settling a tool batch that consumes the final `MaxToolCalls` slot MUST stop the run with `StopLimit` without starting another model turn.

#### Scenario: Reaching MaxToolCalls stops before next model turn
ID: `limits.max-tool-calls-stops-before-turn`
- **WHEN** a settled tool batch consumes the final allowed `MaxToolCalls` slot
- **THEN** the run terminates with `StopLimit` without issuing another model call

### Requirement: Resumed child charges parent cost tree

`LimitsState.ResumeBranch` MUST charge the parent's shared cost tree so parent `MaxCost` admission includes resumed child spend.

#### Scenario: Resumed child charges parent cost tree
ID: `limits.resumed-child-charges-parent-cost`
- **WHEN** a suspended child flow resumes and spends additional cost
- **THEN** the parent's `TreeCost` and `MaxCost` admission include the resumed child spend

### Requirement: Recipe deprecation redirects stay governed

Recipe deprecation redirects MUST re-enter applicable per-attempt governance middleware with single settlement at successor pricing.

#### Scenario: Recipe deprecation redirect stays governed
ID: `limits.recipe-redirect-governed`
- **WHEN** `RecipeModelFor` follows a deprecation redirect to a successor profile
- **THEN** the successor attempt passes through configured per-attempt middleware and settles once at successor pricing
