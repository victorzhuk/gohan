# Proposal

## Why

`RunLimits` bounds turns, tool calls, cost, wall clock and sandbox time, but not tokens. A caller that prices models outside gohan, or runs a profile without `Pricing`, has no way to cap how many tokens one run tree consumes. `MaxCost` cannot stand in for it: a zero price leaves the run unbounded.

## What Changes

- Add `RunLimits.MaxTotalTokens int`. Zero means unbounded and never inherits from a preset or a baseline, as for `MaxCost` and `MaxSandboxSeconds`. A negative value fails `Build` naming the flow and the field.
- Define `Usage.InputTokens` as the non-cached, non-cache-write part of the prompt. Adapters normalize provider totals before filling it, so settlement prices and counts a cached prefix once.
- Count `InputTokens + CachedInputTokens + CacheWriteTokens + OutputTokens` from each model call's settled `types.Usage` on the run and the run tree, inside the same ledger charge that adds cost.
- Emit `LimitWarning{Limit: "MaxTotalTokens"}` once per run and limit name when the tree crosses `SoftRatio`. Relay a child's token warning on the parent's stream. Abort with `*LimitExceededError{Limit: "MaxTotalTokens"}`, not resumable, when the tree exceeds the bound before the next model call or tool call.
- Persist the root's spent token total and restore it once for the resumed tree. Preserve warning history per run.
- `Explain`, run-scoped limit middleware and tool prechecks use the resolved value. The bound applies under the native driver and both foreign backends. `WithoutLimits()` removes the preset steps and disables automatic subflow token checks. The resolved bound remains visible.
- No preset sets the field. `Build` does not warn when it is unset.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `limits`: add a per-tree token bound with the settlement, warning, abort, resolution and recovery rules.
- `subflows`: permit recorded limit warnings with a finite ratio on the parent stream and event log.

## Impact

`types.RunLimits` gains one field. Struct growth is permitted by `docs/design/compatibility.md`; keyed literals and comparisons against the presets keep compiling. The run record and the accounting snapshot gain an additive spent-token counter, under the same keyed-literal rule. Enforcement lands in `core/chains` (`LimitsState.charge`, `afterCharge`, `ChargeModelCall`), `std/limit` and the resolution in `core/limits.go`.

`Usage.InputTokens` excludes cached input and cache writes. The OpenAI adapter subtracts both reported categories from `prompt_tokens`, so settlement prices the prefix once. Storage changes are additive: the run record gains a token count and the checkpoint records token warning history. There is no migration or change to a required port. `ModelOptions.MaxTokens` and `ContextBudget` remain per call.