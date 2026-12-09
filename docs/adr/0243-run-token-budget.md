# ADR-0243: Run token budget

Status: accepted

## Decision

`RunLimits` gains `MaxTotalTokens int`, a bound on the tokens one run tree consumes. Each measured model call adds `InputTokens + CachedInputTokens + CacheWriteTokens + OutputTokens` from its settled `Usage` to the run and the tree when cost is charged. `InputTokens` excludes cached input and cache writes.

At or above `SoftRatio`, the limit step emits `LimitWarning{Limit: "MaxTotalTokens"}` once per run. Equality with the cap is allowed. Exceeding the cap aborts with non-resumable `*LimitExceededError{Limit: "MaxTotalTokens"}` and refuses further model and tool admission. A cost warning does not suppress the token warning.

Zero is unbounded and never inherits, following ADR-0207. A negative value fails `Build`. No preset sets the field and `Build` adds no warning for it.

A token bound is needed because `MaxCost` depends on `Pricing`. A profile priced at zero, or a caller that prices outside gohan, leaves the run unbounded in tokens. One summed field keeps the contract small. Separate input and output caps can be added as further fields.

## Consequences

`types.RunLimits` grows by one field. Required ports, `ChildLimits` and `RunBudget` do not change. Children have no fixed token share. `ModelOptions.MaxTokens` and `ContextBudget` keep their per-call meaning. `WithoutLimits()` leaves the bound visible in `Explain`, removes the preset steps and disables the automatic subflow token check.

`MemoryRuns` implements the optional `RunSpendRecorder` port. Before suspension releases the lease, the root row records the tree token total. Resume and recovery restore it once and share it with resumed descendants. Cost keeps its existing attribution. Rows without a token count seed zero. A checkpoint records whether its run already emitted the token warning.

The model limit step adds cost and tokens in one ledger charge. A redirected call settles once at its successor profile's pricing.
