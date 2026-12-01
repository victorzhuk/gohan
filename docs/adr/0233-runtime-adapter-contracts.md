# ADR-0233: Runtime adapter contracts

Status: accepted · Origin: v0.4.2 final review (2026-11-30)

## Decision

Node builders fold at most one tool-use block per call ID. `adkflow.Check` accepts an entry input and returns at its deadline. AG-UI bounds cumulative frame-write time to two minutes per connection. Eino retains one role message per source message. CEL refuses negative budgets and classifies an overrun by its cause. The OpenAI transport contract assigns redirect refusal to the caller when it supplies its own policy or transport.

## Consequences

Existing `Check` calls compile unchanged. A node that ignores cancellation keeps running after the probe returns. A client that accumulates two minutes of backpressure is disconnected and its runs are cancelled.
