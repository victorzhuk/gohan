# Proposal

## Why

The routing and hedge layer has six confirmed defects. The candidate view consumes a half-open breaker probe for endpoints that are never called, so a half-open breaker can stay half-open forever. Caller cancellations rewrite breaker state: they reset the failure count or record a failure the endpoint never caused. The hedge cannot be disabled explicitly, hedges calls that carry no run identity, starts its extra attempt outside admission and stream supervision, and swallows the context error when the caller cancels. An uncapped `Retry-After` lets a server stall a run for hours. The standard model chain composes no per-endpoint retry by default, stack middleware lands inside the flow chain, and the endpoint-chain bypass skips the chain terminal.

## What Changes

- Candidate reads never consume a half-open probe. The attempt that holds a probe settles or releases it, and other outcomes cannot change it.
- Caller-side cancellation leaves breaker state unchanged: it is neither counted as a failure nor treated as a reset.
- `HedgePolicy` gains an explicit `Disabled` flag. A zero `Budget` keeps the documented 0.05 default; disabling goes only through the flag.
- A call without run identity proceeds with its primary attempt alone, because its budget bucket cannot be resolved.
- Bucket bookkeeping stays bounded independently of how many runs the step has seen.
- Both hedge branches use the endpoint pipeline without overlapping on the same endpoint. The secondary rechecks the closed breaker after queueing. Caller cancellation takes precedence over buffered provider errors.
- Standard retry honors capped provider delays and otherwise uses exponential backoff. It declines a retry whose wait would reach the call deadline.
- The standard model chain binds the canonical endpoint pipeline by default, composes the selected candidate over the downstream flow steps, and uses the stack admission hook when configured. Outer stack middleware wraps the flow chain. A deprecation successor enters only after the previous invocation releases admission.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `routing`: probe consumption moves from candidate reads to attempts, and breaker accounting becomes cancellation-neutral.
- `chains`: hedge admission, budget bookkeeping, pipeline sharing and cancellation semantics are pinned; the standard chain assembles the canonical order.
- `model`: honoured `Retry-After` delays are capped.

## Impact

`HedgePolicy` grows one field; handles may grow and no frozen port changes. No stored shapes or journal records change. Existing routing, hedge, bulkhead and retry scenarios keep their IDs and must stay green; the new scenarios pin the repaired semantics.
