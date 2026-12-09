## MODIFIED Requirements

### Requirement: Effective per-flow limit resolution

`Build` SHALL resolve limits per flow from the preset, then the last named `WithLimits`, regardless of option order. Without a preset or baseline it rejects missing or all-zero limits before defaulting. Required zeros inherit the baseline, then defaults. Depth and parallelism bounds must be positive. Reject negatives and invalid `SoftRatio`. In a named override, zero `MaxCost`, `MaxTotalTokens`, `MaxSandboxSeconds` or `ConsumerStall` stays unbounded over any positive baseline.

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

## ADDED Requirements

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