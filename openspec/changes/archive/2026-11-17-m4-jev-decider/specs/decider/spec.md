# decider delta

## ADDED Requirements

### Requirement: Jev decider adapter

`adapter/jev` SHALL implement `types.Decider[S, D]` by marshalling `S` as the state sent to the provider, requesting output typed by `D`'s schema, and mapping the returned probability onto `Decision.Confidence`. A successful decision MUST carry a value that matches `D`'s schema and a `Confidence` in `[0, 1]`, and the consulted decider MUST record a `gohan.decide` span naming the decider. The adapter MUST NOT add a port method, a `Decision` field or a metric name.

#### Scenario: schema-validated Jev decision
ID: `decider.jev-schema-validated`
- WHEN a `jev` decider for a schema-typed `D` returns a probability in `[0, 1]` together with a value that matches `D`'s schema
- THEN `Decide` returns that value with `Confidence` equal to the probability, and the `gohan.decide` span names the `jev` decider and the consulting step

### Requirement: A failed Jev call is not a decision

A transport failure, a malformed or unsuccessful response, and an answer that does not match `D`'s schema MUST NOT become a `Decision`. `Decide` SHALL return an error and SHALL NOT return a zero-value, defaulted or partially-filled `Decision`; the caller's fail-closed rule then applies unchanged.

#### Scenario: Jev failure closes
ID: `decider.jev-failure-closed`
- WHEN the transport fails, the response is not successful or is malformed, the body does not match `D`'s schema, or the probability is missing, non-numeric or outside `[0, 1]`
- THEN `Decide` returns an error and never a zero-value or partially-filled `Decision`
