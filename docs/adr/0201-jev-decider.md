# ADR-0201: Jev decider contract and blocked transport

Date: 2026-11-17
Status: Proposed (`m4-jev-decider`)
Supersedes: none
Related: ADR-0106, ADR-0204

## Context

The `decider` capability names Jev as an implementation of its port: "Implementations: rules (confidence 1), LLM + schema (`adapter/openai`, `adapter/anthropic`), Jev." (`openspec/specs/decider/spec.md:27`). The intended mapping is stated as "`adapter/jev` implements `Decider[S, D]`: marshals `S` as state, requests output typed by `D`'s schema, maps returned probability to `Confidence`. Primary uses: router, permission gate, guards. Transport pending." (`docs/design/adapters.md:56-58`). The port is frozen and shipped (`core/types/decider.go:5-16`), the schema machinery the mapping needs is shipped (`core/types/tool_schema.go:61`, tag vocabulary in ADR-0106), and `docs/design/architecture.md:167` schedules the module as `m4-jev-decider` while `docs/design/architecture.md:124` records that no module exists.

The transport fact is absent: no official Jev API documentation, endpoint or client exists. The milestone question records the transport as open with the answer "official API once documented" (`docs/overview.md:123`). Without that, no live request can be made, let alone evidenced.

The `Decider contract` requirement already binds every implementation: a decision carries a schema-validated value and a confidence, a decider failure defaults closed, and a consulted decider records a `gohan.decide` span (`openspec/specs/decider/spec.md:20-50`). What the capability does not yet state is what the Jev adapter owes on the paths that are not answers.

## Decision

### The adapter implements the frozen port and changes nothing above it

`adapter/jev` implements `types.Decider[S, D]` unchanged: it marshals `S` as the state, derives `D`'s schema through `types.SchemaBuilder.Schema`, requests output typed by that schema, and maps the returned probability onto `Decision.Confidence` in `[0, 1]`. A successful call records the `gohan.decide` span naming the `jev` decider and the consulting step. No port method, `Decision` field, error class at port level or metric name is added.

### A failed call is not a decision

Every path that is not a schema-valid answer returns an error and leaves the decision unset: transport failure, malformed or unsuccessful response, a body that does not match `D`'s schema, and a missing, non-numeric or out-of-range probability. The adapter never synthesises a zero-value, defaulted or partially-filled `Decision`, and it introduces no fail-closed policy of its own — the caller's rule (`openspec/specs/decider/spec.md:35-40`; `core/types/decider.go:14`) applies once the error arrives.

### The transport is a blocked admission

No official Jev API documentation, endpoint or client exists. The provider call sits behind one client seam inside the module; the state marshalling, schema derivation, answer validation, probability mapping, span and fail-closed rules above the seam are implemented and proven offline from cassette-shaped request and response fixtures. The live rows stay unchecked with the unblock condition "official Jev API documentation and endpoint supplied", following the recorded shape of `2026-11-16-m2-e2b-sandbox`: authored, reviewed, reported blocked and never reported passed. When official documentation arrives the client is implemented behind the same seam, the fixtures are re-verified against the documented envelope and corrected where they differ, and nothing above the seam changes. Until then the `support-triage` example uses the LLM decider path, which its catalog row permits ("classify (Jev or LLM decider)", `docs/design/scenarios.md:184`).

## Consequences

- The `decider` port gains no obligation: every implementation rule the adapter satisfies was already stated, and the adapter adds only the Jev-specific mapping and its failure semantics.
- The adapter contract, the probability mapping and every fail-closed path are proven offline and are testable without a provider, so the blocked transport does not block the contract.
- The wire envelope is provisional until official documentation exists; a fixture pass must never be reported as provider evidence.
- `adapter/jev` ships buildable and pre-v1 with its live transport blocked and its transport leg reported blocked. The blocked row is never ticked, never skipped silently and never counted as passing.
- When the transport is unblocked, the change is confined to the client behind the seam plus a re-verification of the fixtures; the scenarios, the delta and the adapter's exported surface stay as authored.

## References

- `openspec/specs/decider/spec.md:20-50` — the `Decider contract` requirement and its scenarios, which this change extends with the Jev adapter and failure requirements.
- `core/types/decider.go:5-16` — the frozen `Decision` shape and `Decider` port.
- `core/types/tool_schema.go:61` — `SchemaBuilder.Schema`, the schema derivation the adapter uses; tag vocabulary in ADR-0106.
- `docs/design/adapters.md:56-58` — the described Jev mapping.
- `docs/design/architecture.md:124,167` — the scheduled `adapter/jev` role and its milestone child.
- `docs/overview.md:123` — the recorded transport decision.
- `docs/design/scenarios.md:184` — the `support-triage` row permitting the LLM decider path meanwhile.
- ADR-0204 — the milestone scope reconciliation that records the blocked admission.
