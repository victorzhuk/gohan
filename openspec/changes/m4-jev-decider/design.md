# Design

## Context

The `decider` capability freezes the port `types.Decider[S, D any]` with `Decide(ctx, state S) (Decision[D], error)` and `Decision[D]{Value D; Confidence float64}` (`core/types/decider.go:5-16`), and its `Decider contract` requirement already states the obligations that bind every implementation: a decision carries a schema-validated value and a confidence, a failure defaults closed, and a consulted decider records a `gohan.decide` span (`openspec/specs/decider/spec.md:20-50`). The Jev adapter is named as an implementation at `openspec/specs/decider/spec.md:27` and described at `docs/design/adapters.md:56-58`: marshal `S` as state, request output typed by `D`'s schema, map the returned probability to `Confidence`. `docs/design/architecture.md:167` schedules the module as `m4-jev-decider` and `docs/design/architecture.md:124` records that no module exists.

Two facts bound the work:

- The mapping is expressible with shipped machinery. `types.SchemaBuilder.Schema(in reflect.Type) (json.RawMessage, error)` (`core/types/tool_schema.go:61`) derives a JSON schema by reflection, with the tag vocabulary recorded in ADR-0106, so the adapter derives `D`'s schema rather than inventing one.
- The transport fact is absent. No official Jev API documentation, endpoint or reference client exists, in this repository or elsewhere reachable from it. The transport question is recorded open in the milestone questions (`docs/overview.md:123`), whose answer is the official API once documented, with the adapter shipping its contract and wire fixtures until then.

The blocked-admission shape follows the recorded precedent of `2026-11-16-m2-e2b-sandbox`: the repository-side half is authored, implemented offline and reviewed, and every live row stays unchecked with a named unblock condition and is reported blocked, never passed.

## Goals

**Goals**

- A new `adapter/jev` module on the frozen `Decider` port, with the state, schema and probability mapping the capability describes.
- Fail-closed behaviour on every path that is not a schema-valid answer.
- The `gohan.decide` span naming the decider, reusing the existing observability convention.
- Cassette-shaped wire fixtures that pin the request and response envelope offline.
- A blocked admission for the live transport that names its exact unblock condition.

**Non-Goals**

- No change to `core`, `std` or an existing adapter; no new port method, stored shape, error class or metric name.
- No change to the frozen `Decider` method set or the `Decision` shape.
- No third-party Jev client adopted while no official one exists; no invented endpoint.
- No `evals.Judge` work: the release capability keeps its own judges at temperature 0 (`openspec/specs/release/spec.md:44-47`), and this adapter neither imports nor replaces them.
- No scenario id registered at authoring time.
- No example, no live workflow leg, no release tag.

## Decisions

### D1 — Module shape

`adapter/jev` is a separate module `github.com/victorzhuk/gohan/adapter/jev` mirroring the existing adapters: its own `go.mod` with a `replace`-free dependency on the root module, one `use ./adapter/jev` line in `go.work`, and its legs in the explicit module lists in `Taskfile.yml`. It depends only on the root module and the standard library; no third-party Jev package is adopted, because no official one exists and an unofficial one would sit inside a governance boundary.

### D2 — The adapter implements `types.Decider[S, D]` unchanged

```go
// adapter/jev — illustrative; the port is fixed by core/types.
func New[S, D any](opts ...Option) types.Decider[S, D]
```

`Decide` marshals `S` as the state, derives `D`'s JSON schema through `types.SchemaBuilder.Schema` (`core/types/tool_schema.go:61`), sends both to the provider, and maps the answer onto `Decision[D]`. The exported surface is the constructor plus its options, the typed sentinel errors of D4, and the client seam of D5. No method is added to `Decider`, and nothing about `Decision[D]` changes.

### D3 — Schema-typed output, probability to `Confidence`, observable

A successful call returns exactly the value the provider produced, decoded into `D`, with `Confidence` set to the returned probability, which MUST lie in `[0, 1]` — the range the port's own comment states. A probability outside that range is not an answer and is handled by D4. The consulted decider records a `gohan.decide` span naming `jev`, the confidence and the step that consulted it, which is the convention `decider.observable` already specifies; the adapter introduces no second span name and no metric name.

**Sketch — `decider.jev-schema-validated`:** WHEN a `jev` decider for a schema-typed `D` returns a probability in `[0, 1]` together with a value that matches `D`'s schema, THEN `Decide` returns that value with `Confidence` equal to the probability, and the `gohan.decide` span names the `jev` decider.

### D4 — A failed call is not a decision

Every path that is not a schema-valid answer returns an error and leaves `Decision[D]` unset. The adapter never synthesises a zero-value, a best-effort partial value or a default confidence:

- transport failure, malformed response, or a non-success status;
- a body that does not match `D`'s schema, including a missing value field;
- a missing probability, a non-numeric probability, or a probability outside `[0, 1]`.

Typed sentinel errors distinguish a transport failure from a validation failure so a caller can log the difference; the caller's fail-closed rule then applies unchanged, exactly as `Decider contract` states: a permission gate treats the error as `Ask`, a guard as `Block`, a router falls back to `Static` (`openspec/specs/decider/spec.md:35-40`). The adapter adds no new fail-closed policy of its own — it only guarantees that nothing reaches those rules disguised as a decision.

**Sketch — `decider.jev-failure-closed`:** WHEN the transport fails, the response is not successful, the body does not match `D`'s schema, or the probability is missing or outside `[0, 1]`, THEN `Decide` returns an error and never a zero-value or partially-filled `Decision`.

### D5 — Transport seam and cassette-shaped fixtures

The provider call sits behind one small client interface inside the module. The blocking admission is the client's implementation against a real provider; everything above the seam — state marshalling, schema derivation, answer validation, the probability mapping, the span and the fail-closed rules — is transport-independent and is proven offline through recorded request and response fixtures shaped like the wire envelope the client uses. When official documentation arrives, the client is implemented behind the same seam and the same tests keep passing; the envelope fixtures are then re-verified against the documented shape and corrected where they differ.

### D6 — Blocked admission for the live transport

No official Jev API documentation, endpoint or client exists. Every task that needs a live call stays unchecked with the unblock condition "official Jev API documentation and endpoint supplied", following the `2026-11-16-m2-e2b-sandbox` precedent. The unchecked rows state what will be observed when unblocked rather than assuming it. Until then the `support-triage` example uses the LLM decider path, which its catalog row permits ("classify (Jev or LLM decider)", `docs/design/scenarios.md:184`).

### D7 — One delta, two requirements, no id registered at authoring

The `decider` delta adds two requirements: the adapter contract (D2, D3) and the rule that a failed call is not a decision (D4). Both ids it introduces — `decider.jev-schema-validated` and `decider.jev-failure-closed` — are proposed here and registered in `openspec/scenarios.json` at implementation time with `origin: m4-jev-decider` and `deferred_to: "M4"`. The existing `decider.*` scenario ids are untouched and stay owned by the `decider` capability's current tests.

## Frozen contracts

Restated from the milestone contract for this child; nothing here may be moved.

1. **Contract.** `Decider[S, D]` is implemented as shipped: schema-typed output, probability to `Confidence`, fail-closed on error, `gohan.decide` span. No port method, `Decision` field or error class is added.
2. **Blocked admission.** The transport is blocked: no official Jev API documentation, endpoint or client exists. Tasks author the contract and the cassette-shaped wire fixtures; the live rows stay unchecked with the unblock condition "official Jev API documentation and endpoint supplied".
3. **Alternative path.** `support-triage` uses the LLM decider path until the transport is unblocked (`docs/design/scenarios.md:184`).
4. **Scenario registration.** Ids are proposed in `design.md` only. `openspec/scenarios.json` is written at the implementation task 1.1 with `origin` = the child slug and `deferred_to: "M4"`. Authoring never touches the registry.
5. **Spec deltas only.** The capability is amended through this change's `specs/decider/spec.md` delta, never by editing `openspec/specs/decider/spec.md`.
6. **No frozen port changes.** Every addition is a new module, an optional client seam or a typed sentinel error inside the module — never a required port addition.
7. **English and clean output.** Artifacts, comments and commit messages carry no tooling or process references.

## Risks

- **Protocol drift without documentation.** The wire envelope is authored from the shape the capability describes, not from a published API. Mitigated by keeping the transport behind one client seam and by re-verifying the fixtures against official documentation before the live rows are claimed; until then the envelope is explicitly provisional.
- **A fixture pass mistaken for a live pass.** Recorded fixtures prove mapping and fail-closed behaviour, never provider behaviour. Mitigated by the blocked-admission rule: no live row is ticked, and the lane reports the transport blocked.
- **Schema derivation cost per call.** Deriving `D`'s schema on every `Decide` would repeat reflection work. Mitigated by deriving it once at construction and reusing the compiled schema; the adapter caches it on the typed decider.
- **Fail-closed erosion.** A convenience default (a zero decision, a 0.5 confidence) would satisfy a caller and violate the port. Mitigated by the second requirement and by a scenario that asserts the error on every failure path.

## Migration Plan

No migration. The change adds a module, one `use` line in `go.work`, the Jev legs in `Taskfile.yml`, the adapter with its client seam and fixtures, and a two-requirement spec delta. No exported contract outside the new module changes and the frozen `Decider` method set does not move. The module stays pre-v1 and creates no release tag. Until official Jev documentation exists, the module ships buildable with its live tasks blocked and its transport leg reported blocked rather than passed.
