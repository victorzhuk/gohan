# Decider

Capability: `decider` · Spec v1.0 baseline (restructured from gohan-spec v0.13; later decisions live in `docs/adr/`) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `decider` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.7 Decider

```go
type Decision[D any] struct {
	Value      D
	Confidence float64
}

type Decider[S, D any] interface {
	Decide(ctx context.Context, state S) (Decision[D], error)
}
```

Used by: permission gate, guards, router, eval scorers. Implementations: rules (confidence 1), LLM + schema (`adapter/openai`, `adapter/anthropic`), Jev.


## Requirements

### Requirement: Decider contract

A `Decider` MUST return a schema-validated decision with confidence, default closed on error and record a `gohan.decide` span when consulted.

#### Scenario: rules are certain
ID: `decider.rules-confidence-one`
- WHEN a rules-based decider decides
- THEN `Confidence == 1` and no model call occurs

#### Scenario: schema-validated decision
ID: `decider.schema-validated`
- WHEN an LLM decider returns output that does not match the decision schema
- THEN `Decide` returns an error, never a zero-value `Decision`

#### Scenario: decider failure defaults closed
ID: `decider.failure-defaults-closed`
- WHEN a decider used by the permission gate returns an error
- THEN the gate treats the call as `Ask`; a guard decider error is `Block`; a router decider error falls back to `Static`

#### Scenario: decider is observable
ID: `decider.observable`
- WHEN a decider decides inside a chain step
- THEN a `gohan.decide` span records decider name, confidence and the step that consulted it

### Requirement: Jev answer schema validation and decoding

`adapter/jev` MUST enforce the JSON Schema keywords it emits (`minimum`, `maximum`, `minLength`, `maxLength`, `pattern`, required and additional-property rules), refuse unsupported keywords at construction, compare numeric enums exactly against JSON numbers, and accept exactly one bounded JSON document in `decodeAnswer`.

#### Scenario: schema keywords enforced
ID: `jev.schema-keywords-enforced`
- **WHEN** a schema declares bounds, lengths or patterns and an answer violates one
- **THEN** validation rejects the answer; an unsupported keyword is refused before any provider call

#### Scenario: numeric enum matches JSON number
ID: `jev.numeric-enum-matches-json-number`
- **WHEN** a numeric enum contains `1` and `2.5` and the answer carries `1.0` or `2.500`
- **THEN** the answer matches the enum; an unrelated number is rejected

#### Scenario: trailing data rejected
ID: `jev.decode-answer-trailing-data`
- **WHEN** an answer carries a second JSON value, trailing bytes or exceeds the answer size bound
- **THEN** decoding fails before a decision is produced

### Requirement: Jev decider adapter

`adapter/jev` MUST implement `types.Decider[S, D]` by marshalling `S` as the state sent to the provider, requesting output typed by `D`'s schema, and mapping the returned probability onto `Decision.Confidence`. A successful decision MUST carry a value that matches `D`'s schema and a `Confidence` in `[0, 1]`, and the consulted decider MUST record a `gohan.decide` span naming the decider. The adapter MUST NOT add a port method, a `Decision` field or a metric name.

#### Scenario: schema-validated Jev decision
ID: `decider.jev-schema-validated`
- WHEN a `jev` decider for a schema-typed `D` returns a probability in `[0, 1]` together with a value that matches `D`'s schema
- THEN `Decide` returns that value with `Confidence` equal to the probability, and the `gohan.decide` span names the `jev` decider and the consulting step

### Requirement: A failed Jev call is not a decision

A transport failure, a malformed or unsuccessful response, and an answer that does not match `D`'s schema MUST NOT become a `Decision`. `Decide` MUST return an error and MUST NOT return a zero-value, defaulted or partially-filled `Decision`; the caller's fail-closed rule then applies unchanged.

#### Scenario: Jev failure closes
ID: `decider.jev-failure-closed`
- WHEN the transport fails, the response is not successful or is malformed, the body does not match `D`'s schema, or the probability is missing, non-numeric or outside `[0, 1]`
- THEN `Decide` returns an error and never a zero-value or partially-filled `Decision`
