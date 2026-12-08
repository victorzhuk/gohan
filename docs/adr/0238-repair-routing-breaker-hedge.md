# ADR-0238: Repair routing, breaker and hedge semantics

Status: accepted

## Decision

Candidate reads do not reserve half-open probes. The attempt that reserves a probe owns its settlement. A failed probe reopens the breaker before another probe can enter. Caller cancellation, caller deadline and consumer stop release the reservation without changing failure history. Once a stream emits a chunk, fallback does not switch providers.

`HedgePolicy` gains `Disabled`. A nonpositive `Budget` uses the documented 0.05 default and does not disable hedging. A call without run identity uses only its primary. Each spend retires at most one bucket. A returning run receives a fresh budget if its bucket is expired or missing.

The hedge secondary uses the same pipeline as the primary, checks that its breaker is closed after admission, and cannot overlap a primary invocation on the same endpoint. Caller cancellation takes precedence over a buffered provider error.

The standard model chain binds the canonical per-endpoint pipeline by default. Stack middleware wraps the resolved flow chain. Endpoint chains and downstream flow steps compose over the selected endpoint. Routed and direct calls share stack admission when configured. Retry backoff and deprecation dispatch both happen after the previous invocation releases its slot.

Standard retry honors a positive `Retry-After` up to the policy maximum and uses exponential backoff without a provider delay. It refuses to start a retry at or beyond the call deadline.

## Consequences

Binding the standard pipeline by default restores the documented chain. This repair is an exception to the opt-in rule in [compatibility](../design/compatibility.md). `std.ModelChain` and `WithEndpointChain` keep their signatures. The endpoint-chain callback receives the terminal-composed endpoint model.

`HedgePolicy` gains a field; handles may grow and no frozen port changes. Callers that relied on a zero `Budget` disabling the hedge must set `Disabled`. Calls without run identity no longer hedge. The half-open probe is spent only by real attempts, so breakers recover as designed. Server-supplied delays can no longer stall a run past the retry cap or the call deadline.
