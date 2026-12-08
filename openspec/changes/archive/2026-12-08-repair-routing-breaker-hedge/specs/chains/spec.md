## ADDED Requirements

### Requirement: Standard model chain composition

The standard model chain SHALL compose the canonical order: router outermost, hedge inside it, fallback innermost, and per endpoint the breaker, the limiter and the retry before the provider. Stack-level model middleware SHALL wrap the resolved flow chain from outside, and the fallback's endpoint chain SHALL compose over the chain's terminal so admission and stream supervision are never bypassed.

#### Scenario: standard chain assembles the canonical order
ID: `chains.standard-chain-canonical-order`
- **WHEN** the standard model chain is assembled with endpoint chains, by default and with a custom endpoint-chain callback
- **THEN** the order is router, hedge, fallback with per-endpoint breaker, limiter and retry, the callback composes over the chain's terminal instead of bypassing it, and outer stack middleware wraps the flow chain from outside
- **AND** without options the canonical pipeline is bound by default, and a terminal spy observing two providers reports each attempt's candidate identity in middleware order

### Requirement: One admission per provider invocation

Each provider invocation MUST hold one slot when admission is enabled. Routed and direct calls MUST share the stack's admission hook when configured. Retry and hedge invocations each acquire their own slot. A retry MUST release its slot before backoff. A deprecation successor MUST start only after the previous invocation releases its slot.

#### Scenario: retry backoff releases admission
ID: `chains.retry-backoff-releases-admission`
- **WHEN** a capped endpoint's attempt fails before its first chunk and the retry waits its backoff
- **THEN** the slot is free for the whole wait, a competing attempt on the same key can acquire it, and the retry reacquires admission before the provider is re-entered

#### Scenario: cap one admits a single holder
ID: `chains.admission-cap-one-single-slot`
- **WHEN** the limiter's cap is one and one call path runs primary, backoff and retry on the same key
- **THEN** at most one slot is held at any moment and no second admission is taken while the first is live

### Requirement: Hedge disable and run identity

The hedge policy MUST carry an explicit `Disabled` flag: when set, the step MUST forward every call unchanged; the flag is the only global disable. It is separate from the per-run refusal: a run whose `CostTags` resolve its effective rate to zero MUST NOT hedge while the policy stays enabled. Without run identity, the step MUST forward the primary unchanged and MUST NOT allocate a bucket or start an extra attempt.

#### Scenario: hedge disabled by policy
ID: `chains.hedge-disabled`
- **WHEN** the hedge policy sets `Disabled`
- **THEN** no hedge fires however late the first chunk is and the primary proceeds unchanged

#### Scenario: hedge requires run identity
ID: `chains.hedge-requires-run-identity`
- **WHEN** a call carries no run identity in its context
- **THEN** the step forwards the primary without starting an extra attempt and without allocating a budget bucket

#### Scenario: per-run zero rate refuses only that run
ID: `chains.hedge-zero-tag-refusal`
- **WHEN** a run's `CostTags` resolve its effective hedge rate to zero while the policy is not `Disabled`
- **THEN** that run never hedges, the refusal is per run, and other runs keep their resolved rate
- **WHEN** the policy's base `Budget` is zero or negative
- **THEN** both resolve to the documented default rate and neither disables nor gates hedging

### Requirement: Hedge budget default and bounded bookkeeping

A zero `Budget` MUST resolve to the documented default rate. Retired buckets MUST be evicted within a fixed cardinality bound that does not grow with the number of runs the step has seen, the spend path MUST NOT scan every known run per call, and a run returning after eviction MUST restart from a fresh bucket without growing retained state.

#### Scenario: hedge bucket bookkeeping is bounded
ID: `chains.hedge-budget-bookkeeping-bounded`
- **WHEN** two bounded loads of runs accumulate buckets faster than they hedge and idle past the retention bound, measured with a fake clock
- **THEN** retained entries stay within the same fixed bound at both loads and each spend performs work independent of the number of retired runs
- **AND** a run returning after eviction starts from a fresh bucket without growing the retained state

### Requirement: Hedge admission follows the live primary target

At timer fire, the hedge MUST check each target against the primary's live endpoint, including fallback, and the router's closed breakers. Without an eligible target, only the primary continues. After any admission wait the secondary MUST recheck for a closed breaker and MUST NOT take a half-open probe. The branches MUST NOT use the same endpoint concurrently, even after retargeting.

#### Scenario: fallback races the hedge timer
ID: `chains.hedge-skips-live-primary-endpoint`
- **WHEN** the primary falls back to a second endpoint and the hedge timer fires while that endpoint is in flight
- **THEN** the hedge does not start an attempt against the endpoint the live primary is using and forwards the primary alone when no other eligible target exists

### Requirement: Hedge attempts share the endpoint pipeline

The extra attempt a hedge starts MUST run through the same admission, stream supervision and breaker accounting as the primary attempt. A hedged call cancelled by the caller MUST surface the context error to the consumer, both attempts MUST be cancelled and drained before the call returns, and a cancellation MUST NOT end the call as a silently truncated success.

Caller cancellation takes precedence over a buffered provider error that has not been forwarded.

#### Scenario: hedge secondary enters the endpoint pipeline
ID: `chains.hedge-secondary-pipeline`
- **WHEN** the hedge timer fires on a late primary
- **THEN** the extra attempt acquires admission and stream supervision like the primary and its outcome feeds the endpoint's breaker

#### Scenario: cancelled hedge surfaces the context error
ID: `chains.hedge-cancel-surfaces-error`
- **WHEN** the caller cancels a hedged call before any attempt delivers a body chunk
- **THEN** the consumer observes the context error as the terminal result, both attempts are cancelled and drained, and both admission slots are released

#### Scenario: cancellation after winner selection
ID: `chains.hedge-cancel-after-selection`
- **WHEN** the caller cancels after the winner was selected while its stream is open, or the consumer stops iterating the winner
- **THEN** the consumer observes the context error where applicable, the loser's pump has completed, the winner's stream is cancelled and drained, and both admission slots are released
